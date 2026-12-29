package provider

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

func TestRepositoryGroupAnswer_ComparesThePermissionWithTheGroupsDefault(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name              string
		permission        string
		defaultPermission string
		expected          bool
	}{
		{
			name:              "the default",
			permission:        models.PermissionWrite,
			defaultPermission: models.PermissionWrite,
			expected:          true,
		},
		{
			name:              "another permission",
			permission:        models.PermissionRead,
			defaultPermission: models.PermissionWrite,
			expected:          false,
		},
		{
			name:              "an answer that names neither",
			permission:        "",
			defaultPermission: "",
			expected:          false,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			answer, err := repositoryGroupAnswer(&models.GroupPermission{
				Permission: testCase.permission,
				Group:      models.Group{DefaultPermission: testCase.defaultPermission},
			}, nil)

			require.NoError(t, err)
			assert.Equal(t, testCase.expected, answer.equalsDefault)
		})
	}
}
