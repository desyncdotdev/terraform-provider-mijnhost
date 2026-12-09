terraform {
  required_providers {
    mijnhost = {
      source = "desyncdotdev/mijnhost"
    }
  }
}

# The token can also come from the MIJNHOST_TOKEN environment variable.
provider "mijnhost" {}
