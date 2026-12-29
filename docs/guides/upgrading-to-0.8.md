---
page_title: "Upgrading to version 0.8"
subcategory: "Guides"
description: |-
  Version 0.8 does not read the states, the bundles and the configurations of version 0.7: destroy the stacks, keep their volumes, and install them again.
---

# Upgrading to version 0.8

Version 0.8 uses a new nemo. It does not read the states of version 0.7, and its attributes are different. You must destroy each stack with version 0.7, then install it with version 0.8. **The application stops between the two. Its volumes stay, with their data.**

If you are not ready, stay on version 0.7. A constraint such as `~> 0.7` accepts version 0.8, so write three numbers:

```terraform
    nemo = {
      source  = "sntns/nemo"
      version = "~> 0.7.0"
    }
```

## 1. Prepare

- Build your bundles again with nemo 0.22 or later. It refuses those of nemo 0.21.
- Write the new configuration, with the table below, on another branch: step 2 needs the former one.
- Back up the data of the volumes.

## 2. Destroy with version 0.7

Check that `purge_on_destroy` is not `true`, because it removes the volumes. If it is, set it to `false` and **apply**: a destroy reads it in the state. Then:

```shell
terraform destroy -target=nemo_stack.shop
```

## 3. Install with version 0.8

Set `version = "~> 0.8.0"`, put the new configuration in place, then:

```shell
terraform init -upgrade
terraform apply
```

nemo finds the volumes by their names and uses them again. If it says that a volume has another declaration, its driver or its options are not the same as before: give the former ones in `volumes`.

An upgrade no longer removes the images of the former versions: remove them yourself. Keep those of the installed versions, because an uninstall runs their installer.

nemo 0.21 kept its records in a volume of the Docker. It is no longer used: `docker volume rm nemo-records-shop`.

## What changes in the configuration

| Version 0.7 | Version 0.8 |
|---|---|
| `installations = [{ name = "api" }]` | `installations = { api = {} }`: a map, by name |
| `target.tls` | `tls` in the provider block. Remove it from `target`: Terraform ignores it there, and says nothing |
| `DOCKER_TLS_VERIFY` and `DOCKER_CERT_PATH` with a `host` | `tls` in the provider block: these variables are now only used with `DOCKER_HOST` |
| `timeouts.read` | gone: remove it, Terraform ignores it and says nothing |
| `target.volumes.records` | `records`, a folder or a bucket: see [Sharing the records](sharing-records) |
| `purge_on_destroy` | `remove_volumes_on_destroy`, only for a destroy: the volumes of an installation that you remove from the configuration now stay |
| `installer.kubernetes.kubeconfig = "PATH"` | `installer.kubernetes.kubeconfig` in the provider block, with a source |
| `installer.kubernetes.namespace` left out | required |
| A secret in `parameters` | `parameters_wo` |
| A credential that a bundle needs to uninstall, in the resource | in the provider block |
| `id` | `name` |
| `objects`, `content_hash` | gone: `installed` and `installations.NAME.last_run` say what changes |
| A dependency that is not in `installations` | add it: nemo no longer adds it for you |
| A parameter or a credential that no bundle declares | remove it: it is now an error in an installation, and a warning in the stack |
| The import ID `tcp://HOST/shop` | `shop,RECORDS` |
| `host` and `context` of the data source `nemo_stack` and of the list | `records` |

## Example

Version 0.7:

```terraform
resource "nemo_stack" "shop" {
  name             = "shop"
  remote           = "docker://registry.example.com/shop/{{ .Component }}:{{ .Version }}"
  purge_on_destroy = false

  target = {
    orchestrator = "swarm"
    host         = "tcp://10.1.0.10:2376"
    tls = {
      ca = {
        path = "certs/ca.pem"
      }
    }
  }

  installations = [
    {
      name    = "api"
      version = "1.4.0"
    },
  ]
}
```

Version 0.8:

```terraform
provider "nemo" {
  tls = {
    ca = {
      path = "certs/ca.pem"
    }
  }
}

resource "nemo_stack" "shop" {
  name   = "shop"
  remote = "docker://registry.example.com/shop/{{ .Component }}:{{ .Version }}"

  target = {
    orchestrator = "swarm"
    host         = "tcp://10.1.0.10:2376"
  }

  installations = {
    api = {
      version = "1.5.0"
    }
  }
}
```

The version of the bundle is new too, because you built it again.
