package provider

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"

	fwresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// importCommand is a terraform import command in an example, its id in single quotes or bare.
var importCommand = regexp.MustCompile(`(?m)^terraform import \S+ '?([^'\s]+)'?$`)

// importable is a resource whose import id the documentation shows.
type importable interface {
	// importForm returns the resource's import id form.
	importForm() importID
}

// TestExamples_ImportIDsHaveTheirResourcesForm parses every import id an example shows with its
// resource's own parser, so the documentation cannot drift from it.
func TestExamples_ImportIDsHaveTheirResourcesForm(t *testing.T) {
	for _, newResource := range (&bitbucketProvider{}).Resources(t.Context()) {
		r := newResource()
		var metadata fwresource.MetadataResponse
		r.Metadata(t.Context(), fwresource.MetadataRequest{ProviderTypeName: "bitbucket"}, &metadata)

		t.Run(metadata.TypeName, func(t *testing.T) {
			form, ok := r.(importable)
			require.True(t, ok, "%s has no import form", metadata.TypeName)

			example, err := os.ReadFile(filepath.Join("..", "..", "examples", "resources", metadata.TypeName, "import.sh"))
			require.NoError(t, err)

			commands := importCommand.FindAllStringSubmatch(string(example), -1)
			require.NotEmpty(t, commands, "import.sh shows no terraform import")

			for _, command := range commands {
				_, err := form.importForm().parse(command[1])
				assert.NoError(t, err, "the import id %s", command[1])
			}
		})
	}
}

// importForm returns the resource's import id form, for the documentation's test.
func (r *variableResource[M, P]) importForm() importID {
	return r.kind.importID
}
