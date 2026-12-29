# The latest version of the bundle api from 1.4, and before 2. A plan that finds a newer one
# upgrades the stack.
data "nemo_bundle" "api" {
  repository         = "registry.example.com/shop/api"
  version_constraint = "~> 1.4"
}

resource "nemo_stack" "shop" {
  name = "shop"

  target = {
    orchestrator = "swarm"
    host         = "ssh://deploy@prod-1.example.com"
  }

  installations = {
    api = {
      repository = data.nemo_bundle.api.repository
      version    = data.nemo_bundle.api.version
    }
  }
}
