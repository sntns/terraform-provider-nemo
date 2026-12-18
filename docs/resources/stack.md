---
page_title: "nemo_stack Resource - nemo"
subcategory: ""
description: |-
  A stack: bundles deployed together on one target, as nemo deploys a manifest with nemo up. Each apply brings the stack to its configuration: it installs the bundles it lists, upgrades those installed, and uninstalls those it no longer lists. Reading it reads the records of its installations on the target, so that an installation nemo changed with --force shows in the next plan. The networks, volumes, configs and secrets the installations declare are in objects, whether one installation uses each or several share it, and a plan shows those the apply adds or removes. Destroying it uninstalls every installation. A stack its target has already is imported, not created. Planning loads the bundles it installs or upgrades, from their registry, layout or bundle.json: one that is not there, or is another installation's, fails the plan rather than the apply.
  The records of its installations are kept on its target (records: target in nemo's manifest): nemo reads them from any machine that imported manifest, and refuses to write the stack without --force.
  nemo bounds each action on an installation, by its nemo-timeout parameter: 5m unless the stack's parameters give another. timeouts bounds the whole operation on top of it; without it, Terraform waits as long as nemo does.
---

# nemo_stack (Resource)

A stack: bundles deployed together on one target, as nemo deploys a manifest with `nemo up`. Each apply brings the stack to its configuration: it installs the bundles it lists, upgrades those installed, and uninstalls those it no longer lists. Reading it reads the records of its installations on the target, so that an installation nemo changed with `--force` shows in the next plan. The networks, volumes, configs and secrets the installations declare are in `objects`, whether one installation uses each or several share it, and a plan shows those the apply adds or removes. Destroying it uninstalls every installation. A stack its target has already is imported, not created. Planning loads the bundles it installs or upgrades, from their registry, layout or `bundle.json`: one that is not there, or is another installation's, fails the plan rather than the apply.

The records of its installations are kept on its target (`records: target` in nemo's manifest): nemo reads them from any machine that imported `manifest`, and refuses to write the stack without `--force`.

nemo bounds each action on an installation, by its `nemo-timeout` parameter: `5m` unless the stack's `parameters` give another. `timeouts` bounds the whole operation on top of it; without it, Terraform waits as long as nemo does.

## Example Usage

```terraform
# Two bundles of a registry, deployed with Swarm on a Docker reached over SSH.
resource "nemo_stack" "shop" {
  name   = "shop"
  remote = "docker://registry.example.com/shop/{{ .Component }}:{{ .Version }}"
  target = { orchestrator = "swarm", host = "ssh://deploy@prod-1.example.com" }

  installations = [
    { name = "api", version = "1.4.0" },
    { name = "frontend", version = "1.4.0" },
  ]
}
```

Every setting of a stack, with a write-only secret, TLS to the target and a volume type on NFS:

```terraform
# A secret that neither the plan nor the state keeps: an ephemeral value, given by value_wo.
variable "database_password" {
  type      = string
  ephemeral = true
}

resource "nemo_stack" "shop" {
  name   = "shop"
  remote = "docker://registry.example.com/shop/{{ .Component }}:{{ .Version }}"

  target = {
    orchestrator = "swarm"
    host         = "tcp://10.1.0.10:2376"
    tls = {
      ca   = { path = "certs/ca.pem" }
      cert = { path = "certs/cert.pem" }
      key  = { env = "DOCKER_KEY" }
    }
    volumes = {
      data = {
        driver  = "local"
        options = { type = "nfs", o = "addr=10.0.0.20,rw,nfsvers=4{{AppendJoin .Options \",\"}}", device = ":/exports/{{.Stack}}/{{.Name}}" }
        provision = {
          directory = "{{.Stack}}/{{.Name}}"
          volume    = { driver = "local", options = { type = "nfs", o = "addr=10.0.0.20,rw,nfsvers=4", device = ":/exports" } }
        }
      }
    }
  }

  parameters = {
    domain    = "shop.example.com"
    log-level = "info"
  }

  credentials = {
    tls-certificate = { path = "certs/shop.pem" }
    tls-key         = { env = "SHOP_TLS_KEY" }
  }

  installations = [
    {
      name    = "database"
      version = "2.1.0"
      credentials = {
        # Bump value_wo_version to give a new password: Terraform can't compare a write-only value.
        database-password = { value_wo = var.database_password, value_wo_version = "1" }
      }
    },
    {
      name       = "api"
      version    = "1.4.0"
      parameters = { log-level = "debug" }
    },
    { name = "frontend", version = "1.4.0" },
  ]

  # nemo bounds each action by nemo-timeout, 5m unless parameters give another: this bounds a whole apply.
  timeouts = {
    create = "30m"
    update = "30m"
  }
}

# For nemo, from where it reaches the target: nemo stack import manifest.yaml
output "manifest" {
  value     = nemo_stack.shop.manifest
  sensitive = true
}
```

<!-- schema generated by tfplugindocs -->
## Schema

### Required

- `installations` (Attributes List) The installations of the stack, one per bundle, installed in the order of their dependencies. (see [below for nested schema](#nestedatt--installations))
- `name` (String) The stack's name: Swarm names its services `<name>_<service>`, in 63 characters. Changing it replaces the stack.
- `target` (Attributes) Where the stack is deployed: one Docker, and the orchestrator that deploys there. (see [below for nested schema](#nestedatt--target))

### Optional

- `credentials` (Attributes Map) Credentials, by name, for every installation whose bundle declares them. An installation's own come over them. Each is read where Terraform runs, from one source. (see [below for nested schema](#nestedatt--credentials))
- `installer` (Attributes) Where gill, the installer, runs: on the target, the default, or as a Job in a Kubernetes cluster that reaches the target over `tcp://`. (see [below for nested schema](#nestedatt--installer))
- `parameters` (Map of String) Parameters, by name, for every installation whose bundle declares them. An installation's own come over them.
- `purge_on_destroy` (Boolean) Destroying the stack, or an installation it no longer lists, also removes their volumes, **data included**. Default: `false`, the volumes are kept for the next install.
- `remote` (String) Where the bundles of the installations that give a version alone are: a template of `{{ .Component }}`, the installation's name, and `{{ .Version }}`, its version, such as `docker://ghcr.io/sntns/{{ .Component }}:{{ .Version }}`.
- `timeouts` (Attributes) (see [below for nested schema](#nestedatt--timeouts))

### Read-Only

- `content_hash` (String, Sensitive) The SHA-256 of the installations' bundle files, in their order, and of the values of the credentials given by `path`, `env` or `command`, computed at plan time: a bundle rebuilt at the same path, or a value changed behind the same source, changes it, and the next apply deploys it.
- `id` (String) The stack's name.
- `manifest` (String, Sensitive) The stack's manifest, in YAML, for `nemo stack import`: nemo then reads the stack, its status and its logs, from where it reaches the target. Its paths are absolute, from where Terraform runs, and its values, `value` or `value_wo`, are redacted, as nemo's records keep them: an action of nemo that needs one asks for it.
- `objects` (Attributes List) The networks, volumes, configs and secrets the installations declare on the target, by kind then name, each with the installations that use it: one, or several that share it, alike. Read from nemo's records, as of each installation's last install or upgrade. A plan works them out as `nemo up` plans before it acts, so that it shows those the apply adds or removes, and only those. They are known after apply only when the configuration itself is, or when a credential's value or a `bundle.json` changed since the last apply, as `content_hash` is: the apply reads them anew. (see [below for nested schema](#nestedatt--objects))

<a id="nestedatt--installations"></a>
### Nested Schema for `installations`

Required:

- `name` (String) The installation's name, its bundle's.

Optional:

- `credentials` (Attributes Map) This installation's credentials, over the stack's. Each is read where Terraform runs, from one source. (see [below for nested schema](#nestedatt--installations--credentials))
- `external` (Attributes) Makes the installation one provided outside the stack, such as a managed database instead of the bundle the others require: nemo deploys nothing for it, and gives the bundles that require it the outputs given here. It then has no `version`, `repository`, `file`, `parameters`, `credentials` or `override`. One the stack installed before is uninstalled at the next apply. (see [below for nested schema](#nestedatt--installations--external))
- `file` (String) A `bundle.json`, instead of `remote` or `repository`: its content is followed by `content_hash`.
- `override` (String) A compose document, as YAML, that nemo merges over the bundle's compose files: what this stack changes of the bundle, such as `file("proxy.override.yaml")`. It can't change an image nor add a service. A secret or a config it adds reads its content from a credential of the stack, named after its variable in lowercase with dashes.
- `parameters` (Map of String) This installation's parameters, over the stack's.
- `repository` (String) The bundle's repository in a registry, instead of `remote`: `ghcr.io/sntns/whoami`.
- `version` (String) The bundle's version: with `remote`, or with `repository`. Reading the stack sets the version deployed.

<a id="nestedatt--installations--credentials"></a>
### Nested Schema for `installations.credentials`

Optional:

- `command` (String) A command, whose output is the value.
- `env` (String) An environment variable.
- `path` (String) A file.
- `value` (String, Sensitive) The value itself, which the state keeps.
- `value_wo` (String, [Write-only](https://developer.hashicorp.com/terraform/language/resources/ephemeral#write-only-arguments)) The value itself, write-only: neither the plan nor the state keeps it, with Terraform 1.11 or later, from an ephemeral resource for instance. Terraform can't compare it: change `value_wo_version` to give a new one.
- `value_wo_version` (String) Changed, the next apply gives `value_wo` again.


<a id="nestedatt--installations--external"></a>
### Nested Schema for `installations.external`

Optional:

- `outputs` (Attributes Map) The outputs it gives, by name, each read where Terraform runs, from one source, as a credential is. (see [below for nested schema](#nestedatt--installations--external--outputs))

<a id="nestedatt--installations--external--outputs"></a>
### Nested Schema for `installations.external.outputs`

Optional:

- `command` (String) A command, whose output is the value.
- `env` (String) An environment variable.
- `path` (String) A file.
- `value` (String, Sensitive) The value itself, which the state keeps.
- `value_wo` (String, [Write-only](https://developer.hashicorp.com/terraform/language/resources/ephemeral#write-only-arguments)) The value itself, write-only: neither the plan nor the state keeps it, with Terraform 1.11 or later, from an ephemeral resource for instance. Terraform can't compare it: change `value_wo_version` to give a new one.
- `value_wo_version` (String) Changed, the next apply gives `value_wo` again.




<a id="nestedatt--target"></a>
### Nested Schema for `target`

Required:

- `orchestrator` (String) `swarm` or `compose`. Changing it replaces the stack.

Optional:

- `context` (String) A docker context to reach the target with, instead of `host`.
- `host` (String) The address of the target's Docker: `tcp://`, `ssh://user@host` or `unix://`. With neither `host` nor `context`, the provider's, with its `tls`; else the environment's: `DOCKER_HOST`, the current docker context, or the local socket.
- `images` (String) How the images reach the target: `registry`, which each node pulls them from, or `load`, into its one daemon. Default: `registry`.
- `tls` (Attributes) The TLS of a `tcp://` host, in PEM, instead of `DOCKER_CERT_PATH` and `DOCKER_TLS_VERIFY`. Each part is read from a source, as a credential is, and the manifest keeps the source. (see [below for nested schema](#nestedatt--target--tls))
- `volumes` (Attributes Map) The target's volume types, by name: what a volume of a bundle with that `x-nemo-volume` type is made of. The driver, its options and the provisioned directory are templates of `{{.Stack}}`, `{{.Name}}` and `{{.Options}}`. The type `records` makes the volume of the stack's records, with `nemo-records` as its `{{.Name}}`: on a swarm of several managers, a storage they all mount, where each finds the same records. Without it, the records are in a local volume of the Docker the provider reaches. (see [below for nested schema](#nestedatt--target--volumes))

<a id="nestedatt--target--tls"></a>
### Nested Schema for `target.tls`

Optional:

- `ca` (Attributes) The CA of the daemon's certificate. Default: the system's. (see [below for nested schema](#nestedatt--target--tls--ca))
- `cert` (Attributes) The client's certificate, with its key. (see [below for nested schema](#nestedatt--target--tls--cert))
- `key` (Attributes) The client's key, with its certificate. (see [below for nested schema](#nestedatt--target--tls--key))

<a id="nestedatt--target--tls--ca"></a>
### Nested Schema for `target.tls.ca`

Optional:

- `command` (String) A command, whose output is the value.
- `env` (String) An environment variable.
- `path` (String) A file.
- `value` (String, Sensitive) The value itself, which the state keeps.


<a id="nestedatt--target--tls--cert"></a>
### Nested Schema for `target.tls.cert`

Optional:

- `command` (String) A command, whose output is the value.
- `env` (String) An environment variable.
- `path` (String) A file.
- `value` (String, Sensitive) The value itself, which the state keeps.


<a id="nestedatt--target--tls--key"></a>
### Nested Schema for `target.tls.key`

Optional:

- `command` (String) A command, whose output is the value.
- `env` (String) An environment variable.
- `path` (String) A file.
- `value` (String, Sensitive) The value itself, which the state keeps.



<a id="nestedatt--target--volumes"></a>
### Nested Schema for `target.volumes`

Optional:

- `driver` (String) The volume driver. Default: `local`.
- `options` (Map of String) The driver's options.
- `provision` (Attributes) A directory to create for each volume before the volume, in the storage `volume` mounts. (see [below for nested schema](#nestedatt--target--volumes--provision))

<a id="nestedatt--target--volumes--provision"></a>
### Nested Schema for `target.volumes.provision`

Required:

- `directory` (String) The directory, in the storage.
- `volume` (Attributes) The storage the directory is created in. (see [below for nested schema](#nestedatt--target--volumes--provision--volume))

<a id="nestedatt--target--volumes--provision--volume"></a>
### Nested Schema for `target.volumes.provision.volume`

Optional:

- `driver` (String) The volume driver. Default: `local`.
- `options` (Map of String) The driver's options.





<a id="nestedatt--credentials"></a>
### Nested Schema for `credentials`

Optional:

- `command` (String) A command, whose output is the value.
- `env` (String) An environment variable.
- `path` (String) A file.
- `value` (String, Sensitive) The value itself, which the state keeps.
- `value_wo` (String, [Write-only](https://developer.hashicorp.com/terraform/language/resources/ephemeral#write-only-arguments)) The value itself, write-only: neither the plan nor the state keeps it, with Terraform 1.11 or later, from an ephemeral resource for instance. Terraform can't compare it: change `value_wo_version` to give a new one.
- `value_wo_version` (String) Changed, the next apply gives `value_wo` again.


<a id="nestedatt--installer"></a>
### Nested Schema for `installer`

Optional:

- `driver` (String) `docker` or `kubernetes`. Default: `docker`.
- `kubernetes` (Attributes) The cluster of the `kubernetes` driver. (see [below for nested schema](#nestedatt--installer--kubernetes))

<a id="nestedatt--installer--kubernetes"></a>
### Nested Schema for `installer.kubernetes`

Optional:

- `kubeconfig` (String) The kubeconfig of the cluster. Default: `KUBECONFIG`, `~/.kube/config`, else the cluster Terraform runs in.
- `namespace` (String) The namespace of the Job.



<a id="nestedatt--timeouts"></a>
### Nested Schema for `timeouts`

Optional:

- `create` (String) How long the first apply may take, every installation included. Default: as long as nemo's actions take.
- `delete` (String) How long destroying the stack may take. Default: as long as nemo's actions take.
- `read` (String) How long reading the stack may take. Default: as long as it takes.
- `update` (String) How long an apply may take, every installation included. Default: as long as nemo's actions take.


<a id="nestedatt--objects"></a>
### Nested Schema for `objects`

Read-Only:

- `kind` (String) `network`, `volume`, `config` or `secret`.
- `name` (String) Its name on the target.
- `users` (List of String) The installations that use it, by name.

## Import

A stack nemo deployed is imported by its name, on the environment's Docker, or by the address of its Docker and its name. It takes the address it reached as its target's, the rest of its target and its installer from the records on the target, and its installations' names and versions. Whoever reaches the target can write these records: an import takes from them no TLS of the address nor kubeconfig, which would be read where Terraform runs, and no bundle nor override, which nemo would load there and give the stack's credentials. The configuration gives them, and the first plan after an import shows them.

In Terraform v1.5.0 and later, and in OpenTofu, with an [`import` block](https://developer.hashicorp.com/terraform/language/import):

```terraform
import {
  to = nemo_stack.shop
  id = "tcp://10.1.0.10:2376/shop"
}
```

With the `import` command:

```shell
# A stack nemo deployed, on the environment's Docker (DOCKER_HOST, the current docker context)
terraform import nemo_stack.shop shop

# On another Docker: its address, then the stack's name
terraform import nemo_stack.shop tcp://10.1.0.10:2376/shop
```
