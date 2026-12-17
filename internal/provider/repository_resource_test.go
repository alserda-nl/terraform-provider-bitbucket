package provider

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/stretchr/testify/assert"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
)

func TestUpdateError_NamesTheWaysOutOfARefusedName(t *testing.T) {
	nameTaken := &client.APIError{
		Method:     http.MethodPut,
		Path:       "/2.0/repositories/acme/site",
		StatusCode: http.StatusBadRequest,
		Message:    "name: acme already has a repository with this name.",
		Fields:     map[string][]string{"name": {"acme already has a repository with this name."}},
	}
	cases := []struct {
		name           string
		repositoryName string
		slug           string
		refusal        error
		expected       []string
		unexpected     []string
	}{
		{
			name:           "a slug a name makes can be kept by a rename to it",
			repositoryName: "Website Docs",
			slug:           "site",
			refusal:        nameTaken,
			expected: []string{
				`as "Website Docs" makes website-docs, other than a rename to a name whose slug is free`,
				`To keep the slug, rename the repository to "site" in Bitbucket's web interface`,
			},
		},
		{
			name:           "a slug no name makes cannot be kept",
			repositoryName: "Website Docs",
			slug:           "site--old",
			refusal:        nameTaken,
			expected:       []string{`as "Website Docs" makes website-docs`},
			unexpected:     []string{"To keep the slug"},
		},
		{
			name:           "a slug its name makes shows Bitbucket's refusal alone",
			repositoryName: "Site",
			slug:           "site",
			refusal:        nameTaken,
			unexpected:     []string{"Bitbucket refuses every change"},
		},
		{
			name:           "another refusal of a repository at a slug its name does not make shows alone",
			repositoryName: "Website Docs",
			slug:           "site",
			refusal: &client.APIError{
				Method:     http.MethodPut,
				Path:       "/2.0/repositories/acme/site",
				StatusCode: http.StatusBadRequest,
				Message:    "description: invalid",
				Fields:     map[string][]string{"description": {"invalid"}},
			},
			unexpected: []string{"Bitbucket refuses every change"},
		},
		{
			name:           "another error shows alone",
			repositoryName: "Website Docs",
			slug:           "site",
			refusal:        errors.New("connection refused"),
			unexpected:     []string{"Bitbucket refuses every change"},
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			state := repositoryModel{
				Name: types.StringValue(testCase.repositoryName),
				Slug: types.StringValue(testCase.slug),
			}

			actual := updateError(state, testCase.refusal, "an API token")

			assert.Equal(t, fmt.Sprintf("Cannot update repository %s", testCase.slug), actual.Summary())
			assert.Contains(t, actual.Detail(), testCase.refusal.Error())
			for _, expected := range testCase.expected {
				assert.Contains(t, actual.Detail(), expected)
			}
			for _, unexpected := range testCase.unexpected {
				assert.NotContains(t, actual.Detail(), unexpected)
			}
		})
	}
}
