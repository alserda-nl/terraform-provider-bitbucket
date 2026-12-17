# By the workspace, the repository, the branch and the file's path. A branch whose name holds a slash
# works too: the import takes the branch the repository has.
terraform import bitbucket_commit_file.readme 'acme/website/main/README.md'
terraform import bitbucket_commit_file.values 'acme/website/feature/login/deploy/values.yaml'
