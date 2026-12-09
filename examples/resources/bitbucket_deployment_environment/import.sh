# By the environment's UUID, in braces:
terraform import bitbucket_deployment_environment.production 'acme/website/{4f9c2a71-3d8e-4b6a-9c0d-2e7f1a5b8c3d}'

# Or by its name:
terraform import bitbucket_deployment_environment.production 'acme/website/Production'
