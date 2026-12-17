package provider

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWithDefaults_KeepsABranchUnknownUntilTheApplyKnowsIt(t *testing.T) {
	config := branchingModelModel{
		Development: types.ObjectUnknown(developmentTypes),
		Production:  types.ObjectUnknown(productionTypes),
		BranchType:  types.SetNull(branchTypeElement),
	}
	var plan branchingModelModel

	diags := plan.withDefaults(config)

	require.False(t, diags.HasError(), "%v", diags)
	assert.True(t, plan.Development.IsUnknown())
	assert.True(t, plan.Production.IsUnknown())
}
