# By the variable's UUID, in braces:
terraform import bitbucket_workspace_variable.registry_user 'acme/{0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f}'

# Or by its key:
terraform import bitbucket_workspace_variable.registry_user acme/REGISTRY_USER
