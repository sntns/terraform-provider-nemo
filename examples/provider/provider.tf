terraform {
  required_providers {
    nemo = {
      source  = "sntns/nemo"
      version = "~> 0.8.0"
    }
  }
}

# The Docker of the stacks whose target has neither host nor context. Without this host, it is
# the one that the docker command uses.
provider "nemo" {
  host = "tcp://10.1.0.10:2376"

  tls = {
    ca = {
      path = "certs/ca.pem"
    }
    cert = {
      path = "certs/cert.pem"
    }
    key = {
      env = "DOCKER_KEY"
    }
  }
}
