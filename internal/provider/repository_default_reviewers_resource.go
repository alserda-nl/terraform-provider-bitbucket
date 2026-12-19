package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

// repositoryDefaultReviewersType is the resource's type.
const repositoryDefaultReviewersType = "bitbucket_repository_default_reviewers"

// repositoryDefaultReviewersModel is bitbucket_repository_default_reviewers's arguments and attributes.
type repositoryDefaultReviewersModel struct {
	// Workspace is the workspace the repository is in.
	Workspace types.String `tfsdk:"workspace"`
	// Repository is the slug of the repository the reviewers are of.
	Repository types.String `tfsdk:"repository"`
	// defaultReviewersFields are the set's own attributes.
	defaultReviewersFields
}

func (m *repositoryDefaultReviewersModel) defaultReviewers() *defaultReviewersFields {
	return &m.defaultReviewersFields
}

func (m *repositoryDefaultReviewersModel) parents() []string {
	return []string{m.Workspace.ValueString(), m.Repository.ValueString()}
}

// newRepositoryDefaultReviewersResource is bitbucket_repository_default_reviewers.
func newRepositoryDefaultReviewersResource() resource.Resource {
	return &defaultReviewersResource[repositoryDefaultReviewersModel, *repositoryDefaultReviewersModel]{
		kind: defaultReviewersKind{
			typeName: repositoryDefaultReviewersType,
			parent:   "repository",
			description: "A repository's own default reviewers, without those it takes from its project, which " +
				"`bitbucket_project_default_reviewers` holds. One resource holds the repository's whole set: a reviewer added " +
				"or removed outside Terraform shows in the next plan, and removing the resource removes every reviewer it " +
				"holds. Bitbucket refuses a reviewer who cannot read the repository. One who loses read access later stays " +
				"a default reviewer, but Bitbucket leaves them out of the repository's default reviewer lists, the effective " +
				"one too, until the access returns: the provider keeps them in the state and warns at every plan, and " +
				"removing them from `reviewers` removes them in Bitbucket. An import reads the list, so it does not find " +
				"such a reviewer. An API token needs the scopes `read:pullrequest:bitbucket` and `admin:repository:bitbucket`.",
			reviewers: "The reviewers' UUIDs, in braces and lowercase, as Bitbucket answers them; at least one. " +
				"`bitbucket_workspace_members` gives the UUIDs of a workspace's members.",
			parentAttributes: map[string]schema.Attribute{
				"workspace":  workspaceAttribute(),
				"repository": repositoryAttribute(),
			},
			importID: importID{
				resourceType: repositoryDefaultReviewersType,
				parts: []importPart{
					{attribute: "workspace", slug: true},
					{attribute: "repository"},
				},
				drfaust92: "owner/repository/reviewers",
			},
			list: func(ctx context.Context, c *client.Client, parents []string) ([]string, error) {
				reviewers, err := c.PullRequests.ListDefaultReviewers(ctx, parents[0], parents[1])
				return accountUUIDs(reviewers), err
			},
			add: func(ctx context.Context, c *client.Client, parents []string, reviewer string) error {
				_, err := c.PullRequests.AddDefaultReviewer(ctx, parents[0], parents[1], reviewer)
				return err
			},
			remove: func(ctx context.Context, c *client.Client, parents []string, reviewer string) error {
				return c.PullRequests.RemoveDefaultReviewer(ctx, parents[0], parents[1], reviewer)
			},
			hidden: func(ctx context.Context, c *client.Client, parents []string, reviewer string) error {
				_, err := c.PullRequests.GetDefaultReviewer(ctx, parents[0], parents[1], reviewer)
				return err
			},
		},
		conversion: repositoryDefaultReviewersConversion(),
	}
}

// repositoryDefaultReviewersConversion converts DrFaust92's bitbucket_default_reviewers: owner becomes
// workspace, and its id is dropped.
func repositoryDefaultReviewersConversion() drfaust92Conversion[repositoryDefaultReviewersModel] {
	return drfaust92Conversion[repositoryDefaultReviewersModel]{
		typeName:     "bitbucket_default_reviewers",
		identifiedBy: []string{"workspace", "repository"},
		convert: func(ctx context.Context, old drfaust92State) (repositoryDefaultReviewersModel, diag.Diagnostics) {
			reviewers, diags := old.StringSetAt("reviewers")

			return repositoryDefaultReviewersModel{
				Workspace:  old.WorkspaceAt("owner"),
				Repository: old.StringAt("repository"),
				defaultReviewersFields: defaultReviewersFields{
					Reviewers:        reviewers,
					resourceSettings: noSettings(ctx),
				},
			}, diags
		},
	}
}

// accountUUIDs returns the UUIDs of accounts.
func accountUUIDs(accounts []models.Account) []string {
	uuids := make([]string, 0, len(accounts))
	for _, account := range accounts {
		uuids = append(uuids, account.UUID)
	}

	return uuids
}
