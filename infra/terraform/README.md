# Infrastructure as Code (`infra/terraform`)

This repository ships two zero-cost / credit-safe Terraform (OpenTofu-compatible) stacks:

1. **`infra/terraform/free-platform/` (Zero Credit Card Required)**
   - Declaratively manages GitHub Actions deployment environment rules (`production` locked to `master`) and CI configuration variables.
   - Pairs with `render.yaml` (Render Free Docker Web Service) and GitHub Pages (`https://vishalraut2106.github.io/go-gatekeeper/`).

2. **`infra/terraform/aws/` (AWS Free Tier / \$200 Credits Safe)**
   - Provisions a single `t3.micro` EC2 host in the default VPC (no paid NAT Gateways), hardened Security Group (`80`/`443` only, optional `ssh_cidr`, IMDSv2 required, encrypted GP3 volume), UFW host firewall, AWS SSM Session Manager access, keyless **GitHub Actions OIDC IAM Role**, and an **AWS Budgets (\$5 alert)** safeguard.
   - Bootstraps the full `docker compose` stack (Nginx + Go Relay + Redis + Prometheus + Alertmanager + Grafana) with Prometheus/Grafana bound privately behind Nginx.

## Quick Verification

```bash
cd infra/terraform/aws
terraform init -backend=false
terraform validate
cp terraform.tfvars.example terraform.tfvars
# terraform plan
```
