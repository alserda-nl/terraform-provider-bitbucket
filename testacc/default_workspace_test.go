package testacc

import (
	"fmt"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"

	"github.com/alserda-nl/go-bitbucket-cloud/fakebitbucket"
)

func TestDefaultWorkspace_IsTheOneOfWhatLeavesItsOwnOut(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	runners := b.workspaceRunners()
	runner := runners.addOutside(t, "tfacc default workspace", "self.hosted", "linux")
	leftOut := b.defaultWorkspaceBlock(b.workspace) + b.objectsInTheWorkspace(p)
	setOnEach := b.providerBlock(noWaitsAgainstTheFake(b)...) + b.objectsInTheWorkspace(p, fmt.Sprintf("workspace = %q", b.workspace))
	nothingToDo := resource.ConfigPlanChecks{
		PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		CheckDestroy: resource.ComposeAggregateTestCheckFunc(
			b.repositoryGone(t, "tfacc-default-workspace"),
			runners.gone(runner.UUID),
		),
		Steps: []resource.TestStep{
			{
				Config: leftOut + runners.importBlock(runner.UUID),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(repositoryAddress, "workspace", b.workspace),
					resource.TestCheckResourceAttr("bitbucket_repository_variable.test", "workspace", b.workspace),
					resource.TestCheckResourceAttr(runnerAddress, "workspace", b.workspace),
					resource.TestCheckResourceAttr("data.bitbucket_workspace.test", "workspace", b.workspace),
					resource.TestCheckResourceAttr("data.bitbucket_workspace.test", "slug", b.workspace),
				),
			},
			{
				// Naming the same workspace on each object changes none of them, and leaving it out again neither.
				Config:           setOnEach,
				ConfigPlanChecks: nothingToDo,
			},
			{
				Config:           leftOut,
				ConfigPlanChecks: nothingToDo,
			},
		},
	})
}

func TestDefaultWorkspace_RefusesToChangeUnderAnObjectThatTakesIt(t *testing.T) {
	t.Parallel()
	b := newFake(t)
	p := b.parents(t)
	b.fake.SeedWorkspace(fakebitbucket.NewWorkspace(fakebitbucket.Workspace.WithSlug("other")))
	repository := func(arguments ...string) string {
		return resourceBlock("bitbucket_repository", append(arguments,
			fmt.Sprintf("project_key = %q", p.projectKey),
			`name = "tfacc-default-workspace"`,
		)...)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		CheckDestroy:             b.repositoryGone(t, "tfacc-default-workspace"),
		Steps: []resource.TestStep{
			{
				Config: b.defaultWorkspaceBlock(b.workspace) + repository(),
			},
			{
				Config:      b.defaultWorkspaceBlock("other") + repository(),
				ExpectError: wrappedMessage(`set workspace = "acme" on the object, or use a provider block with that workspace`),
			},
			{
				// The state holds the slug, so the same workspace's UUID is refused too.
				Config:      b.defaultWorkspaceBlock(b.seeded.UUID) + repository(),
				ExpectError: wrappedMessage("The object is in workspace acme and leaves workspace out"),
			},
			{
				Config:      b.providerBlock(noWaits) + repository(),
				ExpectError: wrappedMessage(`set workspace = "acme" on the object, or use a provider block with that workspace`),
			},
			{
				Config: b.defaultWorkspaceBlock("other") + repository(`workspace = "acme"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

func TestDefaultWorkspace_RefusesCapitalsAndAnEmptyOne(t *testing.T) {
	t.Parallel()
	b := newFake(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config:      b.defaultWorkspaceBlock("Acme") + "data \"bitbucket_workspace\" \"test\" {}\n",
				ExpectError: wrappedMessage(`workspace is "Acme"; a workspace's slug and UUID are lowercase, such as "acme".`),
			},
			{
				Config:      b.defaultWorkspaceBlock("") + "data \"bitbucket_workspace\" \"test\" {}\n",
				ExpectError: wrappedMessage("workspace is empty: it takes a workspace's slug, such as acme, or its UUID in braces."),
			},
		},
	})
}

func TestDefaultWorkspace_RefusesAForkWhoseNameMakesItsParentsSlugInIt(t *testing.T) {
	t.Parallel()
	b := newFake(t)
	p := b.parents(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: b.defaultWorkspaceBlock(b.workspace) + resourceBlock("bitbucket_forked_repository",
					fmt.Sprintf("name = %q", p.repository),
					fmt.Sprintf("parent = { workspace = %q, repository = %q }", b.workspace, p.repository),
				),
				PlanOnly:    true,
				ExpectError: wrappedMessage("which Bitbucket refuses for a fork in its parent's workspace"),
			},
		},
	})
}

// defaultWorkspaceBlock is a provider block whose workspace is workspace, a slug or a UUID in braces,
// and that reads again at once against the fake.
func (b *backend) defaultWorkspaceBlock(workspace string) string {
	return b.providerBlock(append(noWaitsAgainstTheFake(b), fmt.Sprintf("workspace = %q", workspace))...)
}

// objectsInTheWorkspace are a repository, a variable in it, an imported runner and a data source, each
// with arguments after its own.
func (b *backend) objectsInTheWorkspace(p parents, arguments ...string) string {
	return resourceBlock("bitbucket_repository", append([]string{
		fmt.Sprintf("project_key = %q", p.projectKey),
		`name = "tfacc-default-workspace"`,
	}, arguments...)...) +
		resourceBlock("bitbucket_repository_variable", append([]string{
			"repository = bitbucket_repository.test.slug",
			keyArgument("TFACC_DEFAULT_WORKSPACE"),
			`value = "one"`,
		}, arguments...)...) +
		resourceBlock("bitbucket_workspace_pipeline_runner", append([]string{
			`name = "tfacc default workspace"`,
			`labels = ["self.hosted", "linux"]`,
		}, arguments...)...) +
		fmt.Sprintf("data \"bitbucket_workspace\" \"test\" {\n  %s\n}\n", strings.Join(arguments, "\n  "))
}
