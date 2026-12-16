variable "aws_region" {
  type        = string
  description = "AWS region for the Free-Tier / credit-backed relay host"
  default     = "us-east-1"
}

variable "instance_type" {
  type        = string
  description = "EC2 instance type (t3.micro or t2.micro qualifies for AWS Free Tier)"
  default     = "t3.micro"
}

variable "ssh_cidr" {
  type        = string
  description = "Optional CIDR allowed to SSH (port 22). Leave null to disable public SSH and use AWS SSM Session Manager instead."
  default     = null
}

variable "key_name" {
  type        = string
  description = "Optional existing EC2 key pair name for SSH access"
  default     = null
}

variable "github_repo" {
  type        = string
  description = "GitHub repository allowed to assume the OIDC deploy role"
  default     = "VishalRaut2106/go-gatekeeper"
}

variable "relay_image" {
  type        = string
  description = "OCI container image deployed on the EC2 instance"
  default     = "ghcr.io/vishalraut2106/gatekeeper-relay:latest"
}

variable "monthly_budget_usd" {
  type        = string
  description = "Monthly AWS spend threshold that triggers budget alerts"
  default     = "5"
}

variable "budget_alert_emails" {
  type        = list(string)
  description = "Email addresses notified if AWS monthly spend approaches threshold"
  default     = []
}
