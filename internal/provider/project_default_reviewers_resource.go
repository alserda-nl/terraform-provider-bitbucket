package provider

import (
	"context"
	"errors"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
)

// projectDefaultReviewersType is the resource's type, the same as DrFaust92's.
const projectDefaultReviewersType = "bitbucket_project_default_reviewers"

// notAProjectReviewer is Bitbucket's refusal to read or remove a user who is not one of the project's
// default reviewers.
const notAProjectReviewer = "The given user does not exist as a reviewer for the given project"

// projectDefaultReviewersModel is bitbucket_project_default_reviewers's arguments and attributes.
type projectDefaultReviewersModel struct {
	// Workspace is the workspace the project is in.
	Workspace types.String `tfsdk:"workspace"`
	// ProjectKey is the key of the project the reviewers are of.
	ProjectKey types.String `tfsdk:"project_key"`
	// defaultReviewersFields are the set's own attributes.
	defaultReviewersFields
}

func (m *projectDefaultReviewersModel) defaultReviewers() *defaultReviewersFields {
	return &m.defaultReviewersFields
}

func (m *projectDefaultReviewersModel) parents() []string {
	return []string{m.Workspace.ValueString(), m.ProjectKey.ValueString()}
}

// The framework finds UpgradeState by a type assertion, so this checks it at build time.
var _ resource.ResourceWithUpgradeState = projectDefaultReviewersResource{}

// projectDefaultReviewersResource is bitbucket_project_default_reviewers, which a provider switch
// carries too, as DrFaust92's type has the same name.
type projectDefaultReviewersResource struct {
	*defaultReviewersResource[projectDefaultReviewersModel, *projectDefaultReviewersModel]
}

// UpgradeState converts DrFaust92's bitbucket_project_default_reviewers after a provider switch.
func (r projectDefaultReviewersResource) UpgradeState(context.Context) map[int64]resource.StateUpgrader {
	return r.conversion.upgraders()
}

// newProjectDefaultReviewersResource is bitbucket_project_default_reviewers.
func newProjectDefaultReviewersResource() resource.Resource {
	return projectDefaultReviewersResource{&defaultReviewersResource[projectDefaultReviewersModel, *projectDefaultReviewersModel]{
		kind: defaultReviewersKind{
			typeName: projectDefaultReviewersType,
			parent:   "project",
			description: "A project's default reviewers, which its repositories list among their effective default " +
				"reviewers. One resource holds the project's whole set: a reviewer added or removed outside Terraform shows " +
				"in the next plan, and removing the resource removes every reviewer it holds. A reviewer must be a member " +
				"of the workspace, but needs no access to the project: Bitbucket keeps one without it in the project's list. " +
				"An API token needs the scopes `read:pullrequest:bitbucket` and `admin:project:bitbucket`.",
			reviewers: "The reviewers' UUIDs, in braces and lowercase, as Bitbucket answers them; at least one. " +
				"`bitbucket_workspace_members` gives the UUIDs of a workspace's members.",
			parentAttributes: map[string]schema.Attribute{
				"workspace":   workspaceAttribute(),
				"project_key": projectKeyAttribute("The key of the project the reviewers are of."),
			},
			importID: importID{
				resourceType: projectDefaultReviewersType,
				parts: []importPart{
					{attribute: "workspace", slug: true},
					{attribute: "project_key"},
				},
			},
			list: func(ctx context.Context, c *client.Client, parents []string) ([]string, error) {
				reviewers, err := c.Projects.ListDefaultReviewers(ctx, parents[0], parents[1])
				uuids := make([]string, 0, len(reviewers))
				for _, reviewer := range reviewers {
					uuids = append(uuids, reviewer.User.UUID)
				}

				return uuids, err
			},
			add: func(ctx context.Context, c *client.Client, parents []string, reviewer string) error {
				_, err := c.Projects.AddDefaultReviewer(ctx, parents[0], parents[1], reviewer)
				return err
			},
			remove: func(ctx context.Context, c *client.Client, parents []string, reviewer string) error {
				return c.Projects.RemoveDefaultReviewer(ctx, parents[0], parents[1], reviewer)
			},
			notAReviewer: func(err error) bool {
				var apiErr *client.APIError

				return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusBadRequest && apiErr.Message == notAProjectReviewer
			},
		},
		conversion: projectDefaultReviewersConversion(),
	}}
}

// projectDefaultReviewersConversion converts DrFaust92's bitbucket_project_default_reviewers: project
// becomes project_key, and its id is dropped.
func projectDefaultReviewersConversion() drfaust92Conversion[projectDefaultReviewersModel] {
	return drfaust92Conversion[projectDefaultReviewersModel]{
		typeName:     projectDefaultReviewersType,
		identifiedBy: []string{"workspace", "project_key"},
		convert: func(ctx context.Context, old drfaust92State) (projectDefaultReviewersModel, diag.Diagnostics) {
			reviewers, diags := old.StringSetAt("reviewers")

			return projectDefaultReviewersModel{
				Workspace:  old.WorkspaceAt("workspace"),
				ProjectKey: old.StringAt("project"),
				defaultReviewersFields: defaultReviewersFields{
					Reviewers:        reviewers,
					resourceSettings: noSettings(ctx),
				},
			}, diags
		},
	}
}
