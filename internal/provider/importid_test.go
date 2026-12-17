package provider

import (
	"context"
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	fwresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var _ fwresource.ResourceWithImportState = (*objectResource)(nil)

func TestImportID_String(t *testing.T) {
	cases := []struct {
		name     string
		id       importID
		expected string
	}{
		{
			name: "a UUID in braces",
			id: importID{
				resourceType: "bitbucket_repository_variable",
				parts:        []importPart{{attribute: "workspace"}, {attribute: "repository"}, {attribute: "uuid", uuid: true}},
			},
			expected: "workspace/repository/{uuid}",
		},
		{
			name:     "a last part that keeps the rest of the id",
			id:       branchImportID(),
			expected: "workspace/repository/name",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			assert.Equal(t, testCase.expected, testCase.id.String())
		})
	}
}

func TestImportID_Parse(t *testing.T) {
	id := objectImportID()

	cases := []struct {
		name          string
		value         string
		expected      []string
		expectedError string
	}{
		{
			name:     "a slug and a braced UUID",
			value:    "acme/{0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f}",
			expected: []string{"acme", "{0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f}"},
		},
		{
			name:     "a UUID in capitals, kept in lowercase",
			value:    "acme/{0B9E1B2D-6B4C-4C5F-9F4E-1A2B3C4D5E6F}",
			expected: []string{"acme", "{0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f}"},
		},
		{
			name:          "a part too few",
			value:         "acme",
			expectedError: `"acme" does not have the form workspace/{uuid}: it has fewer parts`,
		},
		{
			name:          "a part too many",
			value:         "acme/website/{0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f}",
			expectedError: `"acme/website/{0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f}" does not have the form workspace/{uuid}: it has more parts`,
		},
		{
			name:          "an empty part",
			value:         "/{0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f}",
			expectedError: `"/{0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f}" does not have the form workspace/{uuid}: its workspace is empty`,
		},
		{
			name:          "a UUID without its braces",
			value:         "acme/0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f",
			expectedError: `"acme/0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f" does not have the form workspace/{uuid}: its uuid, 0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f, is not a UUID in braces`,
		},
		{
			name:          "a UUID with more after its braces",
			value:         "acme/{0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f}x",
			expectedError: `"acme/{0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f}x" does not have the form workspace/{uuid}: its uuid, {0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f}x, is not a UUID in braces`,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			actual, err := id.parse(testCase.value)

			if testCase.expectedError != "" {
				assert.EqualError(t, err, testCase.expectedError)
				return
			}

			require.NoError(t, err)
			assert.Equal(t, testCase.expected, actual)
		})
	}
}

func TestImportID_ParseKeepsTheRestOfTheIDInTheLastPart(t *testing.T) {
	cases := []struct {
		name          string
		value         string
		expected      []string
		expectedError string
	}{
		{
			name:     "a branch name with a slash",
			value:    "acme/website/feature/login",
			expected: []string{"acme", "website", "feature/login"},
		},
		{
			name:     "a branch name without one",
			value:    "acme/website/main",
			expected: []string{"acme", "website", "main"},
		},
		{
			name:          "a part too few",
			value:         "acme/website",
			expectedError: `"acme/website" does not have the form workspace/repository/name: it has fewer parts`,
		},
		{
			name:          "an empty last part",
			value:         "acme/website/",
			expectedError: `"acme/website/" does not have the form workspace/repository/name: its name is empty`,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			actual, err := branchImportID().parse(testCase.value)

			if testCase.expectedError != "" {
				assert.EqualError(t, err, testCase.expectedError)
				return
			}

			require.NoError(t, err)
			assert.Equal(t, testCase.expected, actual)
		})
	}
}

func TestImportID_ParseTakesAWholeNumberForANumberPart(t *testing.T) {
	cases := []struct {
		name          string
		value         string
		expected      []string
		expectedError string
	}{
		{
			name:     "a restriction's id",
			value:    "acme/website/84001215",
			expected: []string{"acme", "website", "84001215"},
		},
		{
			name:          "an id with a letter",
			value:         "acme/website/8400x",
			expectedError: `"acme/website/8400x" does not have the form workspace/repository/id: its id, 8400x, is not a whole number`,
		},
		{
			name:          "a negative id",
			value:         "acme/website/-1",
			expectedError: `"acme/website/-1" does not have the form workspace/repository/id: its id, -1, is not a whole number`,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			actual, err := branchRestrictionImportID().parse(testCase.value)

			if testCase.expectedError != "" {
				assert.EqualError(t, err, testCase.expectedError)
				return
			}

			require.NoError(t, err)
			assert.Equal(t, testCase.expected, actual)
		})
	}
}

func TestImportID_OfIsTheInverseOfParse(t *testing.T) {
	cases := []struct {
		name   string
		id     importID
		values []string
	}{
		{
			name:   "a slug and a braced UUID",
			id:     objectImportID(),
			values: []string{"acme", "{0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f}"},
		},
		{
			name:   "a branch name with a slash",
			id:     branchImportID(),
			values: []string{"acme", "website", "feature/login"},
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			actual := testCase.id.of(testCase.values...)

			parsed, err := testCase.id.parse(actual)
			require.NoError(t, err)
			assert.Equal(t, testCase.values, parsed)
		})
	}
}

func TestImportID_AlreadyThereNamesTheImportID(t *testing.T) {
	cases := []struct {
		name            string
		id              importID
		what            string
		values          []string
		expectedSummary string
		expectedDetail  string
	}{
		{
			name:            "a slug and a braced UUID",
			id:              objectImportID(),
			what:            "object deploy",
			values:          []string{"acme", "{0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f}"},
			expectedSummary: "Bitbucket already has the object deploy",
			expectedDetail: "Import it instead of creating it, by its import id acme/{0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f}:\n\n" +
				"  terraform import 'bitbucket_test_object.<name>' 'acme/{0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f}'\n\n" +
				"or with an import block in the configuration:\n\n" +
				"  import {\n" +
				"    to = bitbucket_test_object.<name>\n" +
				"    id = \"acme/{0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f}\"\n" +
				"  }",
		},
		{
			name:            "a quote, which would end the shell line's quotes",
			id:              branchImportID(),
			what:            "branch it's",
			values:          []string{"acme", "website", "it's"},
			expectedSummary: "Bitbucket already has the branch it's",
			expectedDetail: "Import it instead of creating it, by its import id acme/website/it's:\n\n" +
				`  terraform import 'bitbucket_branch.<name>' 'acme/website/it'\''s'` + "\n\n" +
				"or with an import block in the configuration:\n\n" +
				"  import {\n" +
				"    to = bitbucket_branch.<name>\n" +
				"    id = \"acme/website/it's\"\n" +
				"  }",
		},
		{
			name:            "${ and %{, which Terraform would read as a template",
			id:              branchImportID(),
			what:            "branch ${x}-%{y}",
			values:          []string{"acme", "website", "${x}-%{y}"},
			expectedSummary: "Bitbucket already has the branch ${x}-%{y}",
			expectedDetail: "Import it instead of creating it, by its import id acme/website/${x}-%{y}:\n\n" +
				"  terraform import 'bitbucket_branch.<name>' 'acme/website/${x}-%{y}'\n\n" +
				"or with an import block in the configuration:\n\n" +
				"  import {\n" +
				"    to = bitbucket_branch.<name>\n" +
				"    id = \"acme/website/$${x}-%%{y}\"\n" +
				"  }",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			actual := testCase.id.alreadyThere(testCase.what, testCase.values...)

			assert.Equal(t, diag.SeverityError, actual.Severity())
			assert.Equal(t, testCase.expectedSummary, actual.Summary())
			assert.Equal(t, testCase.expectedDetail, actual.Detail())
		})
	}
}

// objectImportID is bitbucket_test_object's import id form: workspace/{uuid}.
func objectImportID() importID {
	return importID{
		resourceType: "bitbucket_test_object",
		parts:        []importPart{{attribute: "workspace"}, {attribute: "uuid", uuid: true}},
	}
}

func (r *objectResource) ImportState(ctx context.Context, req fwresource.ImportStateRequest, resp *fwresource.ImportStateResponse) {
	objectImportID().importState(ctx, req, resp)
}

func TestImportID_ImportsByTheID(t *testing.T) {
	t.Parallel()
	config := testObject()

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories(newObjectStore()),
		Steps: []resource.TestStep{
			{
				Config: testProviderBlock() + config,
			},
			{
				Config:        testProviderBlock() + config,
				ResourceName:  "bitbucket_test_object.test",
				ImportState:   true,
				ImportStateId: "acme/{00000000-0000-4000-8000-000000000001}",
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					if len(states) != 1 {
						return fmt.Errorf("the import gave %d objects, not 1", len(states))
					}

					expected := map[string]string{
						"workspace": "acme",
						"uuid":      "{00000000-0000-4000-8000-000000000001}",
						"name":      "deploy",
					}
					for attribute, value := range expected {
						if actual := states[0].Attributes[attribute]; actual != value {
							return fmt.Errorf("the import gave %s %q, not %q", attribute, actual, value)
						}
					}

					return nil
				},
			},
			{
				Config:        testProviderBlock() + config,
				ResourceName:  "bitbucket_test_object.test",
				ImportState:   true,
				ImportStateId: "acme/00000000-0000-4000-8000-000000000001",
				ExpectError:   regexp.MustCompile(`Invalid import id for bitbucket_test_object`),
			},
		},
	})
}

// variableImportID is a form whose last part is a UUID in braces or else a key, and whose workspace
// is a lowercase slug, as a repository variable's.
func variableImportID() importID {
	return importID{
		resourceType: "bitbucket_repository_variable",
		parts: []importPart{
			{attribute: "workspace", slug: true},
			{attribute: "repository"},
			variableIDPart(),
		},
	}
}

func TestImportID_FormsNameTheAlternativeOfAUUID(t *testing.T) {
	assert.Equal(t, "workspace/repository/{uuid} or workspace/repository/key", variableImportID().forms())
	assert.Equal(t, "workspace/repository/name", branchImportID().forms())
}

func TestImportID_ParseAUUIDOrAKey(t *testing.T) {
	cases := []struct {
		name               string
		value              string
		expected           []string
		expectedAttributes []string
		expectedError      string
	}{
		{
			name:               "a UUID in braces",
			value:              "acme/website/{0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f}",
			expected:           []string{"acme", "website", "{0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f}"},
			expectedAttributes: []string{"workspace", "repository", "uuid"},
		},
		{
			name:               "a key",
			value:              "acme/website/DEPLOY_TOKEN",
			expected:           []string{"acme", "website", "DEPLOY_TOKEN"},
			expectedAttributes: []string{"workspace", "repository", "key"},
		},
		{
			name:               "a workspace's UUID",
			value:              "{0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f}/website/TOKEN",
			expected:           []string{"{0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f}", "website", "TOKEN"},
			expectedAttributes: []string{"workspace", "repository", "key"},
		},
		{
			name:          "a brace without a UUID, which no key starts with",
			value:         "acme/website/{TOKEN}",
			expectedError: `"acme/website/{TOKEN}" does not have the form workspace/repository/{uuid} or workspace/repository/key: its uuid, {TOKEN}, is not a UUID in braces`,
		},
		{
			name:          "a key Bitbucket does not take",
			value:         "acme/website/A-KEY",
			expectedError: `"acme/website/A-KEY" does not have the form workspace/repository/{uuid} or workspace/repository/key: its key, A-KEY, must hold only ASCII letters, digits and underscores, and not start with a digit`,
		},
		{
			name:          "a workspace in capitals",
			value:         "ACME/website/TOKEN",
			expectedError: `"ACME/website/TOKEN" does not have the form workspace/repository/{uuid} or workspace/repository/key: its workspace, ACME, has capitals, which a workspace's slug never has`,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			actual, err := variableImportID().parse(testCase.value)

			if testCase.expectedError != "" {
				assert.EqualError(t, err, testCase.expectedError)
				return
			}

			require.NoError(t, err)
			assert.Equal(t, testCase.expected, actual)
			assert.Equal(t, testCase.expectedAttributes, variableImportID().attributes(actual))
		})
	}
}
