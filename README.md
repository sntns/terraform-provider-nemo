# terraform-provider-nemo

[![Terraform Registry](https://img.shields.io/badge/terraform-sntns%2Fnemo-7B42BC?logo=terraform)](https://registry.terraform.io/providers/sntns/nemo)
[![OpenTofu Registry](https://img.shields.io/badge/opentofu-sntns%2Fnemo-FFDA18?logo=opentofu)](https://search.opentofu.org/provider/sntns/nemo)
[![Latest release](https://img.shields.io/github/v/release/sntns/terraform-provider-nemo?sort=semver)](https://github.com/sntns/terraform-provider-nemo/releases/latest)
[![Release](https://github.com/sntns/terraform-provider-nemo/actions/workflows/release.yml/badge.svg)](https://github.com/sntns/terraform-provider-nemo/actions/workflows/release.yml)
[![License: Apache-2.0](https://img.shields.io/badge/license-Apache--2.0-blue)](LICENSE)

Deploys applications made of containers with [nemo](https://github.com/sntns/nemo), from Terraform or OpenTofu: with Compose on one machine, Swarm on many, or Kubernetes. The resource `nemo_stack` is a list of bundles to deploy together. A bundle is a package of a compose file, with a version.

```hcl
terraform {
  required_providers {
    nemo = {
      source  = "sntns/nemo"
      version = "~> 0.8.0"
    }
  }
}

resource "nemo_stack" "shop" {
  name   = "shop"
  remote = "docker://registry.example.com/shop/{{ .Component }}:{{ .Version }}"

  target = {
    orchestrator = "swarm"
    host         = "ssh://deploy@prod-1.example.com"
  }

  installations = {
    api = {
      version = "1.4.0"
    }
    frontend = {
      version = "1.4.0"
    }
  }
}
```

The plan says which bundles are installed, upgraded and uninstalled. The machine where Terraform runs needs no Docker, and no `nemo` command.

Terraform can also create the Swarm, with the provider [`sntns/swarm`](https://github.com/sntns/terraform-provider-swarm).

## Documentation

It is on the [Terraform Registry](https://registry.terraform.io/providers/sntns/nemo/latest/docs) and on the [OpenTofu Registry](https://search.opentofu.org/provider/sntns/nemo/latest).

- [Getting started](docs/guides/getting-started.md)
- [Secrets](docs/guides/secrets.md)
- [Sharing the records](docs/guides/sharing-records.md)
- [Moving and removing stacks](docs/guides/moving-stacks.md)
- [Adopting stacks](docs/guides/adopting-stacks.md)
- [Upgrading to version 0.8](docs/guides/upgrading-to-0.8.md)
- The resource [`nemo_stack`](docs/resources/stack.md)

## Development

| Command | What it does |
|---|---|
| `make test` | Runs the unit tests. They need `terraform`, and no Docker. |
| `make testacc` | Runs the acceptance tests. They start their own Dockers, in containers of the Docker of your machine. |
| `make lint` | Runs golangci-lint. |
| `make generate` | Writes `docs` again, from the attributes, `templates` and `examples`. |
| `make testdata` | Builds the bundle of the acceptance tests again, with your `nemo`. |

To run the tests with OpenTofu, set `TF_ACC_TERRAFORM_PATH=$(which tofu)` and `TF_ACC_PROVIDER_HOST=registry.opentofu.org`.

## Maintainers

Made and maintained by [Sentiens](https://www.sentiens.fr) ([LinkedIn](https://www.linkedin.com/company/sntns)), by [@ttnlmn](https://github.com/ttnlmn). Issues and pull requests are welcome.
