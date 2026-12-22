package provider

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
)

// bracedUUID is a UUID in braces, as Bitbucket writes them: {0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f}.
var bracedUUID = regexp.MustCompile(`^\{[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}\}$`)

// wholeNumber is a whole number without a sign, as an id Bitbucket counts up: 42001001.
var wholeNumber = regexp.MustCompile(`^[0-9]+$`)

// lowercaseUUID is a UUID in braces as Bitbucket writes it, in lowercase.
var lowercaseUUID = regexp.MustCompile(`^\{[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\}$`)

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
	// drfaust92 is the form of DrFaust92's import id, which a refusal names when it is not this one.
	drfaust92 string
}

// importPart is one part of an import id.
type importPart struct {
	// attribute is the attribute the part sets.
	attribute string
	// uuid says the part is a UUID in braces.
	uuid bool
	// otherwise is the attribute a uuid part sets instead when it holds no brace, as a variable's key does.
	otherwise string
	// otherwiseForm is the form a value for otherwise must have, such as a variable key's.
	otherwiseForm *regexp.Regexp
	// otherwiseRule says otherwiseForm in words, for the error that refuses a value.
	otherwiseRule string
	// slug says the part is a workspace's slug, lowercase, or else its UUID in braces.
	slug bool
	// rest says the part keeps the rest of the id, slashes included; only the last part's counts.
	rest bool
	// number says the part is a whole number, which sets an Int64 attribute, as a branch restriction's id.
	number bool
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

// named names values, the first parts' values, by their attributes: workspace acme, repository website.
func (id importID) named(values []string) string {
	names := make([]string, len(values))
	for i, value := range values {
		names[i] = fmt.Sprintf("%s %s", id.parts[i].attribute, value)
	}

	return strings.Join(names, ", ")
}

// forms returns String, and the form with the attribute a uuid part sets otherwise when there is one:
// "workspace/{uuid} or workspace/key".
func (id importID) forms() string {
	alternative := id
	alternative.parts = slices.Clone(id.parts)
	for i, part := range alternative.parts {
		if part.otherwise != "" {
			alternative.parts[i] = importPart{attribute: part.otherwise}
		}
	}

	if alternative.String() == id.String() {
		return id.String()
	}

	return fmt.Sprintf("%s or %s", id, alternative)
}

// isUUID reports whether value is the part's UUID. A part that takes a key as well holds a UUID only
// in braces, as a key never starts with one.
func (p importPart) isUUID(value string) bool {
	return p.uuid && (p.otherwise == "" || strings.HasPrefix(value, "{"))
}

// attributes returns the attribute each of values sets, in the form's order: a uuid part's value
// without a brace sets the part's otherwise.
func (id importID) attributes(values []string) []string {
	attributes := make([]string, len(id.parts))
	for i, part := range id.parts {
		attributes[i] = part.attribute
		if part.otherwise != "" && !part.isUUID(values[i]) {
			attributes[i] = part.otherwise
		}
	}

	return attributes
}

// notDrFaust92s says that DrFaust92's form is not taken, for a refusal of an id with the wrong number
// of parts, or nothing when DrFaust92's form is this one.
func (id importID) notDrFaust92s() string {
	if id.drfaust92 == "" {
		return ""
	}

	return fmt.Sprintf("; DrFaust92's form, %s, is not taken", id.drfaust92)
}

// parse splits an import id into the values of its parts, its UUIDs in lowercase as Bitbucket writes
// them, or says where it leaves the form.
func (id importID) parse(value string) ([]string, error) {
	limit := -1
	if id.parts[len(id.parts)-1].rest {
		limit = len(id.parts)
	}

	values := strings.SplitN(value, "/", limit)
	switch {
	case len(values) < len(id.parts):
		return nil, fmt.Errorf("%q does not have the form %s: it has fewer parts%s", value, id.forms(), id.notDrFaust92s())
	case len(values) > len(id.parts):
		return nil, fmt.Errorf("%q does not have the form %s: it has more parts%s", value, id.forms(), id.notDrFaust92s())
	}

	for i, part := range id.parts {
		mustBeUUID := part.isUUID(values[i])

		switch {
		case values[i] == "":
			return nil, fmt.Errorf("%q does not have the form %s: its %s is empty", value, id.forms(), part.attribute)
		case mustBeUUID && !bracedUUID.MatchString(values[i]):
			return nil, fmt.Errorf("%q does not have the form %s: its %s, %s, is not a UUID in braces", value, id.forms(), part.attribute, values[i])
		case !mustBeUUID && part.otherwiseForm != nil && !part.otherwiseForm.MatchString(values[i]):
			return nil, fmt.Errorf("%q does not have the form %s: its %s, %s, %s", value, id.forms(), part.otherwise, values[i], part.otherwiseRule)
		case part.slug && !bracedUUID.MatchString(values[i]) && hasCapitals(values[i]):
			return nil, fmt.Errorf("%q does not have the form %s: its %s, %s, has capitals, which a workspace's slug never has", value, id.forms(), part.attribute, values[i])
		case part.number && !wholeNumber.MatchString(values[i]):
			return nil, fmt.Errorf("%q does not have the form %s: its %s, %s, is not a whole number", value, id.forms(), part.attribute, values[i])
		}

		if (mustBeUUID || part.slug) && bracedUUID.MatchString(values[i]) {
			values[i] = strings.ToLower(values[i])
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

// alreadyThere is the error of a create that finds what, such as "object deploy", already in
// Bitbucket: it gives the object's import id, made of values, and both ways to import it.
func (id importID) alreadyThere(what string, values ...string) diag.Diagnostic {
	address := fmt.Sprintf("%s.<name>", id.resourceType)
	objectID := id.of(values...)

	return diag.NewErrorDiagnostic(
		fmt.Sprintf("Bitbucket already has the %s", what),
		fmt.Sprintf(
			"Import it instead of creating it, by its import id %[1]s:\n\n"+
				"  terraform import '%[2]s' %[3]s\n\n"+
				"or with an import block in the configuration:\n\n"+
				"  import {\n    to = %[2]s\n    id = %[4]s\n  }",
			objectID,
			address,
			shellQuoted(objectID),
			hclQuoted(objectID),
		),
	)
}

// shellQuoted returns value in a shell's single quotes: each single quote in it closes the quotes,
// follows as \', and opens them again.
func shellQuoted(value string) string {
	return fmt.Sprintf("'%s'", strings.ReplaceAll(value, "'", `'\''`))
}

// hclQuoted returns value as a quoted Terraform string, ${ and %{ written as $${ and %%{ so that
// Terraform does not read them as a template.
func hclQuoted(value string) string {
	return strconv.Quote(strings.NewReplacer("${", "$${", "%{", "%%{").Replace(value))
}

// invalid returns the error of an import id that has problem.
func (id importID) invalid(problem string) diag.Diagnostic {
	return diag.NewErrorDiagnostic(fmt.Sprintf("Invalid import id for %s", id.resourceType), problem)
}

// importState sets a resource's attributes from its import id; the read that follows fills in the rest.
// The test resource's ImportState, in importid_test.go, shows how a resource calls it.
func (id importID) importState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	values, err := id.parse(req.ID)
	if err != nil {
		resp.Diagnostics.Append(id.invalid(err.Error()))
		return
	}

	for i, attribute := range id.attributes(values) {
		if id.parts[i].number {
			number, err := strconv.ParseInt(values[i], 10, 64)
			if err != nil {
				resp.Diagnostics.Append(id.invalid(fmt.Sprintf("Its %s, %s, is too big.", attribute, values[i])))
				return
			}

			resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(attribute), number)...)
			continue
		}

		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(attribute), values[i])...)
	}
}
