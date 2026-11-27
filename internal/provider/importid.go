package provider

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
)

// bracedUUID is a UUID in braces, as Bitbucket writes them: {0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f}.
var bracedUUID = regexp.MustCompile(`^\{[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}\}$`)

// importID is the form of a resource's import id: the API's path parameters in the API's order,
// joined by "/", each part setting the attribute of its name. A UUID keeps its braces, and a last
// part marked rest keeps the rest of the id, slashes included, as a branch's name can hold them:
//
//	workspace/repository/{uuid}  takes  acme/website/{0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f}
//	workspace/repository/name    takes  acme/website/feature/login, when name is marked rest
type importID struct {
	// resourceType is the resource's type, which the errors name: Terraform shows an import's errors
	// without the resource's address.
	resourceType string
	// parts are the id's parts, in order.
	parts []importPart
}

// importPart is one part of an import id.
type importPart struct {
	// attribute is the attribute the part sets.
	attribute string
	// uuid says the part is a UUID in braces.
	uuid bool
	// rest says the part keeps the rest of the id, slashes included; only the last part's counts.
	rest bool
}

// String returns the form as the documentation and the errors show it: workspace/repository/{uuid}.
// A part that keeps the rest of the id shows as its attribute alone, though its value may hold slashes.
func (id importID) String() string {
	parts := make([]string, len(id.parts))
	for i, part := range id.parts {
		parts[i] = part.attribute
		if part.uuid {
			parts[i] = fmt.Sprintf("{%s}", part.attribute)
		}
	}

	return strings.Join(parts, "/")
}

// parse splits an import id into the values of its parts, or says where it leaves the form.
func (id importID) parse(value string) ([]string, error) {
	limit := -1
	if id.parts[len(id.parts)-1].rest {
		limit = len(id.parts)
	}

	values := strings.SplitN(value, "/", limit)
	switch {
	case len(values) < len(id.parts):
		return nil, fmt.Errorf("%q does not have the form %s: it has fewer parts", value, id)
	case len(values) > len(id.parts):
		return nil, fmt.Errorf("%q does not have the form %s: it has more parts", value, id)
	}

	for i, part := range id.parts {
		switch {
		case values[i] == "":
			return nil, fmt.Errorf("%q does not have the form %s: its %s is empty", value, id, part.attribute)
		case part.uuid && !bracedUUID.MatchString(values[i]):
			return nil, fmt.Errorf("%q does not have the form %s: its %s, %s, is not a UUID in braces", value, id, part.attribute, values[i])
		}
	}

	return values, nil
}

// of returns an object's import id from the values of its parts, in the form's order: the inverse
// of parse.
//
//	of("acme", "website", "feature/login")  -> "acme/website/feature/login"
func (id importID) of(values ...string) string {
	return strings.Join(values, "/")
}

// alreadyThere is the error of a create that finds its object, which what names, already in
// Bitbucket: it gives the object's import id from values and both ways to import it.
func (id importID) alreadyThere(what string, values ...string) diag.Diagnostic {
	address := fmt.Sprintf("%s.<name>", id.resourceType)
	objectID := id.of(values...)

	return diag.NewErrorDiagnostic(
		fmt.Sprintf("Bitbucket already has the %s", what),
		fmt.Sprintf(
			"Import it instead of creating it, by its import id %s:\n\n"+
				"  terraform import '%s' '%s'\n\n"+
				"or with an import block in the configuration:\n\n"+
				"  import {\n    to = %s\n    id = %q\n  }",
			objectID,
			address,
			objectID,
			address,
			objectID,
		),
	)
}

// importState sets a resource's attributes from its import id; the read that follows fills in the rest.
//
//	func variableImportID() importID {
//		return importID{
//			resourceType: "bitbucket_repository_variable",
//			parts:        []importPart{{attribute: "workspace"}, {attribute: "repository"}, {attribute: "uuid", uuid: true}},
//		}
//	}
//
//	func (r *variableResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
//		variableImportID().importState(ctx, req, resp)
//	}
func (id importID) importState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	values, err := id.parse(req.ID)
	if err != nil {
		resp.Diagnostics.AddError(fmt.Sprintf("Invalid import id for %s", id.resourceType), err.Error())
		return
	}

	for i, part := range id.parts {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(part.attribute), values[i])...)
	}
}
