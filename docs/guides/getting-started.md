---
page_title: "Getting started"
subcategory: "Guides"
description: |-
  Build a bundle from a compose file, deploy it on your Docker, change it, and remove it.
---

# Getting started

This guide builds a bundle from a compose file, and deploys it on the Docker of your machine.

You need:

- a running Docker;
- Terraform or OpenTofu. With OpenTofu, write `tofu` instead of `terraform`;
- [nemo](https://github.com/sntns/nemo#install) to build the bundle: `brew install sntns/tap/nemo`.

## 1. Build a bundle

In an empty folder, write `compose.yaml`:

```yaml
x-nemo-bundle:
  name: web
  version: 1.0.0

services:
  whoami:
    image: traefik/whoami:v1.10
    environment:
      WHOAMI_NAME: ${NAME:-first}
    ports:
      - "8080:80"
```

Then build it:

```shell
nemo bundle build -f compose.yaml --image traefik/whoami:v1.10=docker://traefik/whoami:v1.10
```

This writes `bundle.json`. `--image` says where to read the image: the bundle keeps its digest, so it always runs this exact image. The variable `NAME` becomes the parameter `name` of the bundle.

## 2. Deploy it

In the same folder, write `main.tf`:

```terraform
terraform {
  required_providers {
    nemo = {
      source  = "sntns/nemo"
      version = "~> 0.8.0"
    }
  }
}

resource "nemo_stack" "hello" {
  name = "hello"

  target = {
    orchestrator = "compose"
  }

  installations = {
    web = {
      file = "bundle.json"
    }
  }
}
```

There is no address, so nemo uses the Docker that the `docker` command uses.

```shell
terraform init
terraform apply
curl localhost:8080
```

The answer starts with `Name: first`.

## 3. Change it

Give the bundle a parameter:

```terraform
    web = {
      file = "bundle.json"
      parameters = {
        name = "second"
      }
    }
```

```shell
terraform apply
curl localhost:8080
```

The plan shows the new parameter, and `last_run` as known after apply because `web` is upgraded. The answer now starts with `Name: second`. If you build the bundle again, the next plan sees it too. If you remove an installation from `installations`, the next apply uninstalls it.

## 4. Remove it

```shell
terraform destroy
```

If a bundle has volumes, they stay with their data. [Moving and removing stacks](moving-stacks) says how to remove them too.

## Next

- Deploy on another machine: give `target` a `host`, such as `ssh://deploy@server.example.com`.
- To push the bundle to a registry, add `-o docker://registry.example.com/shop/web` to the build command. Then give `repository` and `version` instead of `file`.
- Give the bundles their [secrets](secrets).
