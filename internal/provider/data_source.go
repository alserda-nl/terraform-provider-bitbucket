package provider

import (
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// workspaceDataAttribute is the workspace a data source reads in, by its lowercase slug or braced UUID,
// which its Read takes from workspaceOr.
func workspaceDataAttribute() schema.Attribute {
	return schema.StringAttribute{
		MarkdownDescription: workspaceDescription,
		Optional:            true,
		Computed:            true,
		Validators:          []validator.String{lowercaseSlug{}},
	}
}

// accountIDDataAttribute is an account's Atlassian account ID, as a data source reads it.
func accountIDDataAttribute() schema.Attribute {
	return schema.StringAttribute{
		MarkdownDescription: "The account's Atlassian account ID.",
		Computed:            true,
	}
}

// displayNameDataAttribute is an account's display name, as a data source reads it.
func displayNameDataAttribute() schema.Attribute {
	return schema.StringAttribute{
		MarkdownDescription: "The account's name as Bitbucket shows it.",
		Computed:            true,
	}
}

// nicknameDataAttribute is an account's nickname, as a data source reads it.
func nicknameDataAttribute() schema.Attribute {
	return schema.StringAttribute{
		MarkdownDescription: "The account's nickname.",
		Computed:            true,
	}
}

// objectSet returns a set of objects of attributeTypes, one an item, each with the attributes of values.
func objectSet[T any](attributeTypes map[string]attr.Type, items []T, values func(T) map[string]attr.Value) (types.Set, diag.Diagnostics) {
	elements := make([]attr.Value, 0, len(items))
	for _, item := range items {
		elements = append(elements, types.ObjectValueMust(attributeTypes, values(item)))
	}

	return types.SetValue(types.ObjectType{AttrTypes: attributeTypes}, elements)
}
