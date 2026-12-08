package provider

import (
	"context"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

func TestCallAgain_EndsWithTheContextNotANotFound(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	settings := verifySettings{interval: time.Hour, maxAttempts: 3}

	_, err := callAgain(ctx, settings, "the variable", func() (*models.PipelineVariable, error) {
		cancel()
		return nil, client.ErrNotFound
	})

	require.ErrorIs(t, err, context.Canceled)
	assert.NotErrorIs(t, err, client.ErrNotFound, "a context that ended says nothing about the variable")
}

func TestCallAgain_RefusesSettingsWithoutAnAttempt(t *testing.T) {
	_, err := callAgain(t.Context(), verifySettings{maxAttempts: 0}, "the variable", func() (*models.PipelineVariable, error) {
		return &models.PipelineVariable{}, nil
	})

	assert.Error(t, err)
}

func TestWrittenChecks_CompareTheKeySecuredAndAPlainValue(t *testing.T) {
	plain := variableFields{Key: types.StringValue("TOKEN"), Secured: types.BoolValue(false)}
	secured := variableFields{Key: types.StringValue("TOKEN"), Secured: types.BoolValue(true)}

	cases := []struct {
		name              string
		fields            variableFields
		valueAttribute    string
		answered          models.PipelineVariable
		expectedDiffering []string
	}{
		{
			name:           "an answer as written",
			fields:         plain,
			valueAttribute: "value",
			answered:       models.PipelineVariable{Key: "TOKEN", Value: "x"},
		},
		{
			name:              "another key",
			fields:            plain,
			valueAttribute:    "value",
			answered:          models.PipelineVariable{Key: "OTHER", Value: "x"},
			expectedDiffering: []string{"key"},
		},
		{
			name:              "secured, where plain was written",
			fields:            plain,
			valueAttribute:    "value",
			answered:          models.PipelineVariable{Key: "TOKEN", Secured: true},
			expectedDiffering: []string{"secured", "value"},
		},
		{
			name:              "another write-only value, named as written",
			fields:            plain,
			valueAttribute:    "value_wo",
			answered:          models.PipelineVariable{Key: "TOKEN", Value: "y"},
			expectedDiffering: []string{"value_wo"},
		},
		{
			name:           "a secured value, which Bitbucket never answers",
			fields:         secured,
			valueAttribute: "value",
			answered:       models.PipelineVariable{Key: "TOKEN", Secured: true},
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			var actual []string
			for _, check := range writtenChecks(&testCase.fields, testCase.valueAttribute, "x", &testCase.answered).differing() {
				actual = append(actual, check.attribute)
			}

			assert.Equal(t, testCase.expectedDiffering, actual)
		})
	}
}

func TestVariableConversions_StopAtAnEntryWithoutWhatIdentifiesIt(t *testing.T) {
	cases := []struct {
		name            string
		typeName        string
		entry           string
		expectedMissing string
	}{
		{
			name:            "a workspace variable without its uuid",
			typeName:        "bitbucket_workspace_variable",
			entry:           `{"id": "acme/x", "workspace": "acme", "key": "TOKEN", "value": "x", "secured": false}`,
			expectedMissing: "has no uuid",
		},
		{
			name:            "a repository variable without its repository",
			typeName:        "bitbucket_repository_variable",
			entry:           `{"id": "TOKEN", "key": "TOKEN", "uuid": "{0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f}", "value": "x", "secured": false}`,
			expectedMissing: "has no workspace",
		},
		{
			name:            "a deployment variable without its deployment",
			typeName:        "bitbucket_deployment_variable",
			entry:           `{"id": "{0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f}", "key": "TOKEN", "uuid": "{0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f}", "value": "x", "secured": false}`,
			expectedMissing: "has no workspace",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			server, err := providerserver.NewProtocol6WithError(New("test")())()
			require.NoError(t, err)

			upgraded, err := server.UpgradeResourceState(t.Context(), &tfprotov6.UpgradeResourceStateRequest{
				TypeName: testCase.typeName,
				Version:  0,
				RawState: &tfprotov6.RawState{JSON: []byte(testCase.entry)},
			})
			require.NoError(t, err)

			assert.Nil(t, upgraded.UpgradedState, "nothing upgraded")
			require.Len(t, upgraded.Diagnostics, 1)
			assert.Contains(t, upgraded.Diagnostics[0].Detail, testCase.expectedMissing)
		})
	}
}
