terraform {
  required_version = ">= 1.6.0"

  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "~> 5.0"
    }
  }

  # Optional free-tier remote state backend (uncomment after bootstrapping an S3 bucket):
  # backend "s3" {
  #   bucket       = "your-gatekeeper-tfstate-bucket"
  #   key          = "aws/terraform.tfstate"
  #   region       = "us-east-1"
  #   use_lockfile = true
  #   encrypt      = true
  # }
}

provider "aws" {
  region = var.aws_region

  default_tags {
    tags = {
      Project   = "go-gatekeeper"
      ManagedBy = "terraform"
    }
  }
}
