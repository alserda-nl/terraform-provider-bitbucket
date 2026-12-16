# By the environment's and the variable's UUIDs, in braces:
terraform import bitbucket_deployment_variable.api_url 'acme/website/{4f9c2a71-3d8e-4b6a-9c0d-2e7f1a5b8c3d}/{0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f}'

# Or by the environment's UUID and the variable's key:
terraform import bitbucket_deployment_variable.api_url 'acme/website/{4f9c2a71-3d8e-4b6a-9c0d-2e7f1a5b8c3d}/API_URL'
