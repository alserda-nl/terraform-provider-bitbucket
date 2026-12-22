package provider

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflogtest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
	"github.com/alserda-nl/go-bitbucket-cloud/fakebitbucket"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

// fastVerify reads every millisecond, so a test that runs the reads out does not wait.
func fastVerify() verifySettings {
	return verifySettings{
		interval:    time.Millisecond,
		maxAttempts: 3,
	}
}

// compareName compares the name an object answers with "new".
func compareName(answered string) checks {
	var c checks
	c.addString("name", types.StringValue("new"), answered)
	return c
}

func TestVerifyWrite_ReadsUntilTheObjectShows(t *testing.T) {
	notFound := &client.APIError{
		Method:     http.MethodGet,
		Path:       "/2.0/x",
		StatusCode: http.StatusNotFound,
		Message:    "not found",
	}
	answers := []error{notFound, notFound, nil}
	reads := 0

	actual, answered, diags := verifyWrite(
		t.Context(),
		fastVerify(),
		noSettings(t.Context()).Verify,
		"object",
		func(context.Context) (string, error) {
			reads++
			return "new", answers[reads-1]
		},
		compareName,
	)

	assert.Empty(t, diags)
	assert.Equal(t, 3, reads)
	assert.True(t, answered)
	assert.Equal(t, "new", actual)
}

func TestVerifyWrite_TakesTheResourcesSettingOverTheProviders(t *testing.T) {
	setting := types.ObjectValueMust(
		map[string]attr.Type{"interval": types.StringType, "max_attempts": types.Int64Type},
		map[string]attr.Value{"interval": types.StringNull(), "max_attempts": types.Int64Value(2)},
	)
	reads := 0

	_, _, diags := verifyWrite(
		t.Context(),
		fastVerify(),
		setting,
		"object",
		func(context.Context) (string, error) {
			reads++
			return "old", nil
		},
		compareName,
	)

	require.Len(t, diags, 1)
	assert.Equal(t, 2, reads)
}

func TestVerifyWrite_RefusesASettingThatIsNotVerify(t *testing.T) {
	setting := types.ObjectValueMust(
		map[string]attr.Type{"interval": types.BoolType},
		map[string]attr.Value{"interval": types.BoolValue(true)},
	)

	_, answered, diags := verifyWrite(
		t.Context(),
		fastVerify(),
		setting,
		"object",
		func(context.Context) (string, error) {
			t.Fatal("a setting that does not decode reads nothing")
			return "", nil
		},
		compareName,
	)

	assert.True(t, diags.HasError())
	assert.False(t, answered)
}

func TestVerifyWrite_WarnsWhenTheObjectNeverShows(t *testing.T) {
	actual, answered, diags := verifyWrite(
		t.Context(),
		fastVerify(),
		noSettings(t.Context()).Verify,
		"workspace variable FOO",
		func(context.Context) (string, error) {
			return "", &client.APIError{
				Method:     http.MethodGet,
				Path:       "/2.0/x",
				StatusCode: http.StatusNotFound,
				Message:    "not found",
			}
		},
		compareName,
	)

	assert.False(t, answered)
	assert.Empty(t, actual)

	require.Len(t, diags, 1)
	assert.Equal(t, diag.SeverityWarning, diags[0].Severity(), "a written object that does not show is a warning")
	assert.Equal(t, "Bitbucket does not show the workspace variable FOO yet", diags[0].Summary())
	assert.Equal(
		t,
		"It was written, but no read after the write found it: bitbucket: the object did not read back as expected "+
			"(reads: 3): bitbucket: GET /2.0/x: 404 Not Found; verify.max_attempts of 3 ran out, at a verify.interval of 1ms.\n"+
			"The state keeps the configured values, and the next plan reads it again. If Bitbucket still does not show it "+
			"then, that plan proposes creating it again: wait and plan again rather than apply it.",
		diags[0].Detail(),
	)
}

func TestVerifyWrite_WarnsWhenItCannotReadTheObjectBack(t *testing.T) {
	reads := 0

	_, answered, diags := verifyWrite(
		t.Context(),
		fastVerify(),
		noSettings(t.Context()).Verify,
		"workspace variable FOO",
		func(context.Context) (string, error) {
			reads++
			return "", &client.APIError{
				Method:         http.MethodGet,
				Path:           "/2.0/x",
				StatusCode:     http.StatusForbidden,
				RequiredScopes: []string{"read:pipeline:bitbucket"},
				GrantedScopes:  []string{"write:pipeline:bitbucket"},
			}
		},
		compareName,
	)

	assert.False(t, answered)
	assert.Equal(t, 1, reads, "a 403 ends the reads: a later read answers the same")

	require.Len(t, diags, 1)
	assert.Equal(t, diag.SeverityWarning, diags[0].Severity())
	assert.Equal(t, "Cannot read the workspace variable FOO back after the write", diags[0].Summary())
	assert.Equal(
		t,
		"It was written, but reading it back failed: bitbucket: the object did not read back as expected (reads: 1): "+
			"bitbucket: GET /2.0/x: 403 Forbidden (the credential misses the scopes read:pipeline:bitbucket).\n"+
			"The state keeps the configured values, and the next plan reads it again.",
		diags[0].Detail(),
	)
}

func TestVerifyWrite_WarnsWithTheValuesThatDiffer(t *testing.T) {
	actual, answered, diags := verifyWrite(
		t.Context(),
		fastVerify(),
		noSettings(t.Context()).Verify,
		"workspace variable FOO",
		func(context.Context) (string, error) {
			return "old", nil
		},
		func(answered string) checks {
			var c checks
			c.addString("name", types.StringValue("new"), answered)
			c.addSensitiveString("value", types.StringValue("s3cret"), answered)
			c.addBool("secured", types.BoolValue(true), false)
			c.addInt64("size", types.Int64Value(5), 4)
			// enabled matches, so the warning leaves it out.
			c.addBool("enabled", types.BoolValue(true), true)
			return c
		},
	)

	assert.True(t, answered)
	assert.Equal(t, "old", actual)

	require.Len(t, diags, 1)
	assert.Equal(t, diag.SeverityWarning, diags[0].Severity())
	assert.Equal(t, "Bitbucket answers the workspace variable FOO with other values", diags[0].Summary())
	assert.Equal(
		t,
		"It was written, but the last answer to a read after the write showed:\n"+
			"name: configured \"new\", Bitbucket answered \"old\"\n"+
			"value: differs from the configured value (sensitive)\n"+
			"secured: configured true, Bitbucket answered false\n"+
			"size: configured 5, Bitbucket answered 4\n"+
			"The reads ended: bitbucket: the object did not read back as expected (reads: 3); "+
			"verify.max_attempts of 3 ran out, at a verify.interval of 1ms.\n"+
			"The state keeps the configured values, and the next plan shows the difference if it stays.",
		diags[0].Detail(),
	)
}

func TestVerifyWrite_WarnsWithTheLastAnswerWhenLaterReadsFail(t *testing.T) {
	reads := 0

	actual, answered, diags := verifyWrite(
		t.Context(),
		fastVerify(),
		noSettings(t.Context()).Verify,
		"object",
		func(context.Context) (string, error) {
			reads++
			if reads == 1 {
				return "old", nil
			}

			return "", errors.New("connection refused")
		},
		compareName,
	)

	assert.True(t, answered)
	assert.Equal(t, "old", actual)

	require.Len(t, diags, 1)
	assert.Equal(t, "Bitbucket answers the object with other values", diags[0].Summary())
	assert.Equal(
		t,
		"It was written, but the last answer to a read after the write showed:\n"+
			"name: configured \"new\", Bitbucket answered \"old\"\n"+
			"The reads after it failed: bitbucket: the object did not read back as expected (reads: 3): connection refused; "+
			"verify.max_attempts of 3 ran out, at a verify.interval of 1ms.\n"+
			"The state keeps the configured values, and the next plan shows the difference if it stays.",
		diags[0].Detail(),
	)
}

func TestVerifyWrite_WarnsWithTheLastAnswerWhenAnEarlierReadFoundNothing(t *testing.T) {
	notFound := &client.APIError{
		Method:     http.MethodGet,
		Path:       "/2.0/x",
		StatusCode: http.StatusNotFound,
		Message:    "not found",
	}
	reads := 0

	actual, answered, diags := verifyWrite(
		t.Context(),
		fastVerify(),
		noSettings(t.Context()).Verify,
		"object",
		func(context.Context) (string, error) {
			reads++
			if reads == 1 {
				return "", notFound
			}

			return "old", nil
		},
		compareName,
	)

	assert.True(t, answered)
	assert.Equal(t, "old", actual)

	require.Len(t, diags, 1)
	assert.Equal(t, "Bitbucket answers the object with other values", diags[0].Summary())
	assert.Equal(
		t,
		"It was written, but the last answer to a read after the write showed:\n"+
			"name: configured \"new\", Bitbucket answered \"old\"\n"+
			"The reads ended: bitbucket: the object did not read back as expected (reads: 3); "+
			"verify.max_attempts of 3 ran out, at a verify.interval of 1ms.\n"+
			"The state keeps the configured values, and the next plan shows the difference if it stays.",
		diags[0].Detail(),
	)
}

func TestVerifyWrite_SendsEachReadOnce(t *testing.T) {
	fake := fakebitbucket.New(t)
	fake.SeedWorkspace(fakebitbucket.NewWorkspace(fakebitbucket.Workspace.WithSlug("acme")))
	fake.FailNext(http.StatusServiceUnavailable, 3)
	apiClient := fakeClient(t, fake)

	_, answered, diags := verifyWrite(
		t.Context(),
		fastVerify(),
		noSettings(t.Context()).Verify,
		"workspace acme",
		func(ctx context.Context) (*models.Workspace, error) {
			return apiClient.Workspaces.Get(ctx, "acme")
		},
		func(*models.Workspace) checks {
			return nil
		},
	)

	assert.False(t, answered)
	assert.Len(t, fake.Requests(), 3, "one request a read: the client's retries would send each 503 again")

	require.Len(t, diags, 1)
	assert.Equal(t, "Cannot read the workspace acme back after the write", diags[0].Summary())
}

func TestVerifyWrite_WarnsThatTheObjectDoesNotShowWhenALaterReadFails(t *testing.T) {
	notFound := &client.APIError{
		Method:     http.MethodGet,
		Path:       "/2.0/x",
		StatusCode: http.StatusNotFound,
		Message:    "not found",
	}

	cases := []struct {
		name     string
		lastRead func(context.Context) error
	}{
		{
			name: "with a 5xx",
			lastRead: func(context.Context) error {
				return &client.APIError{
					Method:     http.MethodGet,
					Path:       "/2.0/x",
					StatusCode: http.StatusServiceUnavailable,
					Message:    "unavailable",
				}
			},
		},
		{
			name: "cut by the operation's timeout",
			lastRead: func(ctx context.Context) error {
				<-ctx.Done()
				return context.Cause(ctx)
			},
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			ctx, cancel, timeoutDiags := new(providerData).withTimeout(t.Context(), "create", fixedTimeout(100*time.Millisecond))
			defer cancel()
			require.Empty(t, timeoutDiags)
			reads := 0

			_, answered, diags := verifyWrite(
				ctx,
				fastVerify(),
				noSettings(t.Context()).Verify,
				"object",
				func(ctx context.Context) (string, error) {
					reads++
					if reads < 3 {
						return "", notFound
					}

					return "", testCase.lastRead(ctx)
				},
				compareName,
			)

			assert.False(t, answered)

			require.Len(t, diags, 1)
			assert.Equal(t, "Bitbucket does not show the object yet", diags[0].Summary(), "two reads found nothing, so the next plan may propose creating it")
		})
	}
}

func TestVerifyWrite_EndsWithTheOperationsTimeout(t *testing.T) {
	ctx, cancel, timeoutDiags := new(providerData).withTimeout(t.Context(), "create", func(context.Context, time.Duration) (time.Duration, diag.Diagnostics) {
		return 20 * time.Millisecond, nil
	})
	defer cancel()
	require.Empty(t, timeoutDiags)
	slow := verifySettings{interval: time.Hour, maxAttempts: 20}

	_, _, diags := verifyWrite(
		ctx,
		slow,
		noSettings(t.Context()).Verify,
		"object",
		func(context.Context) (string, error) {
			return "", errors.New("connection refused")
		},
		compareName,
	)

	require.Len(t, diags, 1)
	assert.Equal(t, diag.SeverityWarning, diags[0].Severity(), "a timeout during the reads is reads that ran out")
	assert.Contains(t, diags[0].Detail(), "(reads: 1): timeouts.create of 20ms ran out; the last read: connection refused")
}

func TestVerifyWrite_LogsTheReadsAtDebug(t *testing.T) {
	cases := []struct {
		name            string
		answers         []string
		expectedReads   float64
		expectedMatched bool
	}{
		{
			name:            "the second read matches",
			answers:         []string{"old", "new"},
			expectedReads:   2,
			expectedMatched: true,
		},
		{
			name:            "the reads run out",
			answers:         []string{"old", "old", "old"},
			expectedReads:   3,
			expectedMatched: false,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			var output bytes.Buffer
			reads := 0

			verifyWrite(
				tflogtest.RootLogger(t.Context(), &output),
				fastVerify(),
				noSettings(t.Context()).Verify,
				"object {00000000-0000-4000-8000-000000000001}",
				func(context.Context) (string, error) {
					reads++
					return testCase.answers[reads-1], nil
				},
				compareName,
			)

			lines, err := tflogtest.MultilineJSONDecode(&output)
			require.NoError(t, err)
			require.Len(t, lines, 1)

			assert.Equal(t, "debug", lines[0]["@level"])
			assert.Equal(t, "bitbucket reads after a write", lines[0]["@message"])
			assert.Equal(t, "object {00000000-0000-4000-8000-000000000001}", lines[0]["object"])
			assert.InDelta(t, testCase.expectedReads, lines[0]["reads"], 0)
			assert.Equal(t, testCase.expectedMatched, lines[0]["matched"])
		})
	}
}

func TestChecks_SkipWhatTheConfigurationLeavesOut(t *testing.T) {
	var c checks

	c.addString("description", types.StringNull(), "something")
	c.addString("name", types.StringUnknown(), "something")
	c.addBool("is_private", types.BoolNull(), true)
	c.addInt64("size", types.Int64Unknown(), 5)
	c.addSensitiveString("value", types.StringNull(), "x")

	assert.Empty(t, c)
}

func TestChecks_AddSensitiveStringKeepsNeitherValue(t *testing.T) {
	var c checks

	c.addSensitiveString("value", types.StringValue("s3cret"), "hunter2")
	c.addSensitiveString("token", types.StringValue("same"), "same")

	assert.Equal(t, checks{c[0]}, c.differing())

	for _, format := range []string{"%v", "%+v", "%#v", "%s"} {
		for _, value := range []any{c, c[0], c[1]} {
			shown := fmt.Sprintf(format, value)

			assert.NotContains(t, shown, "s3cret", format)
			assert.NotContains(t, shown, "hunter2", format)
			assert.NotContains(t, shown, "same", format)
		}
	}
}

func TestChecks_String(t *testing.T) {
	c := checks{
		{
			attribute:  "name",
			configured: `"deploy"`,
			answered:   `"Deploy"`,
			differs:    true,
		},
		{
			attribute:  "size",
			configured: "5",
			answered:   "4",
			differs:    true,
		},
		{
			attribute: "value",
			differs:   true,
			sensitive: true,
		},
	}

	assert.Equal(
		t,
		"name: configured \"deploy\", Bitbucket answered \"Deploy\"\n"+
			"size: configured 5, Bitbucket answered 4\n"+
			"value: differs from the configured value (sensitive)",
		c.String(),
	)
}

func TestVerifyWrite_ReadsAfterACreateUntilTheObjectShows(t *testing.T) {
	t.Parallel()
	store := newObjectStore()
	store.hiddenReads = 2

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories(store),
		Steps: []resource.TestStep{
			{
				Config: testProviderBlock() + testObject(`verify    = { interval = "1ms" }`),
				Check: resource.ComposeAggregateTestCheckFunc(
					readsAre(store, 3),
					resource.TestCheckResourceAttr("bitbucket_test_object.test", "name", "deploy"),
					resource.TestCheckResourceAttr("bitbucket_test_object.test", "uuid", "{00000000-0000-4000-8000-000000000001}"),
					resource.TestCheckResourceAttr("bitbucket_test_object.test", "url", objectURL("acme", "{00000000-0000-4000-8000-000000000001}")),
				),
			},
		},
	})

	assert.Empty(t, store.warningsSeen())
}

func TestVerifyWrite_KeepsTheConfiguredValuesWhenBitbucketAnswersOthers(t *testing.T) {
	t.Parallel()
	store := newObjectStore()
	store.staleName = "old"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories(store),
		Steps: []resource.TestStep{
			{
				Config: testProviderBlock() + `
resource "bitbucket_test_object" "test" {
  workspace = "acme"
  name      = "new"
  verify    = { interval = "1ms", max_attempts = 2 }
}
`,
				// The apply warns and keeps "new"; the plan after it reads "old" and shows the difference.
				Check: resource.TestCheckResourceAttr("bitbucket_test_object.test", "name", "new"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PostApplyPostRefresh: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("bitbucket_test_object.test", plancheck.ResourceActionUpdate),
					},
				},
				ExpectNonEmptyPlan: true,
			},
		},
	})

	assert.Equal(t, []string{"Bitbucket answers the object {00000000-0000-4000-8000-000000000001} with other values"}, store.warningsSeen())
}

func TestVerifyWrite_TakesTheProvidersSettingsWhenTheResourceHasNone(t *testing.T) {
	t.Parallel()
	store := newObjectStore()
	store.hiddenReads = 100

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories(store),
		Steps: []resource.TestStep{
			{
				Config: testProviderBlock(`verify = { interval = "1ms", max_attempts = 4 }`) + testObject(),
				// No read answered, so the url only a read gives stays null.
				Check: resource.ComposeAggregateTestCheckFunc(
					readsAre(store, 4),
					resource.TestCheckNoResourceAttr("bitbucket_test_object.test", "url"),
				),
				ExpectNonEmptyPlan: true,
			},
		},
	})

	assert.Equal(t, []string{"Bitbucket does not show the object {00000000-0000-4000-8000-000000000001} yet"}, store.warningsSeen())
}

func TestVerifyWrite_TakesTheResourcesSettingOverTheProvidersAttributeByAttribute(t *testing.T) {
	t.Parallel()
	store := newObjectStore()
	store.hiddenReads = 100

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories(store),
		Steps: []resource.TestStep{
			{
				Config: testProviderBlock(`verify = { interval = "1h", max_attempts = 3 }`) + testObject(`verify    = { interval = "1ms" }`, `timeouts  = { create = "2s" }`),
				// The provider's 3 reads at the resource's interval; at the provider's hour, the create's timeout would end them after one.
				Check:              readsAre(store, 3),
				ExpectNonEmptyPlan: true,
			},
		},
	})
}

// readsAre checks, right after the apply, that the store answered expected reads since its last
// write: the plans that follow read again.
func readsAre(store *objectStore, expected int) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if _, reads := store.counts(); reads != expected {
			return fmt.Errorf("the store answered %d reads since its last write, not %d", reads, expected)
		}

		return nil
	}
}
