# An ephemeral value: Terraform keeps it neither in the plan nor in the state.
variable "database_password" {
  type      = string
  ephemeral = true
}

resource "nemo_stack" "shop" {
  name    = "shop"
  remote  = "docker://registry.example.com/shop/{{ .Component }}:{{ .Version }}"
  records = "s3://shop-deployments/records?region=eu-west-1"

  target = {
    orchestrator = "swarm"
    host         = "ssh://deploy@prod-1.example.com"

    # How this target creates the volumes of the type "data": each one is a folder on NFS.
    volumes = {
      data = {
        driver = "local"
        options = {
          type   = "nfs"
          o      = "addr=10.0.0.20,rw,nfsvers=4"
          device = ":/exports/{{.Stack}}/{{.Name}}"
        }
        provision = {
          directory = "{{.Stack}}/{{.Name}}"
          volume = {
            driver = "local"
            options = {
              type   = "nfs"
              o      = "addr=10.0.0.20,rw,nfsvers=4"
              device = ":/exports"
            }
          }
        }
      }
    }
  }

  # For every bundle that declares them
  parameters = {
    domain    = "shop.example.com"
    log-level = "info"
  }
  credentials = {
    tls-certificate = {
      path = "certs/shop.pem"
    }
    tls-key = {
      env = "SHOP_TLS_KEY"
    }
  }

  installations = {
    database = {
      version = "2.1.0"
      credentials = {
        database-password = {
          value_wo = var.database_password
        }
      }
    }
    api = {
      version = "1.4.0"
      parameters = {
        log-level = "debug"
      }
    }
    frontend = {
      version  = "1.4.0"
      override = file("frontend.override.yaml")
    }
  }

  networks = {
    default = {
      ipam = {
        config = [
          {
            subnet = "10.20.0.0/20"
          },
        ]
      }
    }
  }

  timeouts = {
    create = "30m"
    update = "30m"
  }
}

output "database_url" {
  value     = nemo_stack.shop.outputs["database"]["url"]
  sensitive = true
}
