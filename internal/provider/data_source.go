package provider

import (
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
)

// workspaceDataAttribute is the workspace a data source reads in, by its lowercase slug or braced UUID.
func workspaceDataAttribute() schema.Attribute {
	return schema.StringAttribute{
		MarkdownDescription: "The workspace's slug, as in bitbucket.org/acme, or its UUID in braces.",
		Required:            true,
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

// nicknameDataAttribute is an account's nickname, as a data source reads it.
func nicknameDataAttribute() schema.Attribute {
	return schema.StringAttribute{
		MarkdownDescription: "The account's nickname.",
		Computed:            true,
	}
}
