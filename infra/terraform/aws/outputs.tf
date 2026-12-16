output "relay_public_ip" {
  description = "Public IPv4 address of the EC2 relay host"
  value       = aws_instance.relay_host.public_ip
}

output "relay_health_url" {
  description = "HTTP liveness endpoint served through Nginx"
  value       = "http://${aws_instance.relay_host.public_ip}/healthz"
}

output "github_actions_oidc_role_arn" {
  description = "IAM Role ARN for keyless GitHub Actions deployment via OIDC"
  value       = aws_iam_role.github_deploy.arn
}
