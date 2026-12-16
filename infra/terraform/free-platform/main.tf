data "github_repository" "gatekeeper" {
  full_name = "${var.github_owner}/${var.github_repo}"
}

resource "github_repository_environment" "production" {
  repository  = data.github_repository.gatekeeper.name
  environment = "production"

  deployment_branch_policy {
    protected_branches     = false
    custom_branch_policies = true
  }
}

resource "github_repository_environment_deployment_policy" "master_only" {
  repository     = data.github_repository.gatekeeper.name
  environment    = github_repository_environment.production.environment
  branch_pattern = "master"
}

resource "github_actions_variable" "relay_health_path" {
  repository    = data.github_repository.gatekeeper.name
  variable_name = "RELAY_HEALTH_PATH"
  value         = "/healthz"
}
