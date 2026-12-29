---
page_title: "Secrets"
subcategory: "Guides"
description: |-
  Give the bundles their secrets, and know what Terraform stores.
---

# Secrets

A bundle declares the secrets that it needs: its **credentials**. For each one, the configuration gives a source, and nemo reads the value where Terraform runs.

```terraform
resource "nemo_stack" "shop" {
  # ...

  installations = {
    database = {
      version = "2.1.0"
      credentials = {
        database-password = {
          env = "SHOP_DATABASE_PASSWORD"
        }
      }
    }
  }
}
```

## Which source to use

| Source | The value is | In the state |
|---|---|---|
| `env` | in an environment variable | the name of the variable |
| `path` | in a file | the path |
| `command` | what a command prints, such as `vault kv get -field=password secret/shop` | the command |
| `value_wo` | in the configuration, and Terraform does not store it | not the value |
| `value` | in the configuration | **the value** |

- With `command`, nemo runs the command without a shell: quotes, pipes and `$VARIABLES` do not work. For these, write a script and run it: `command = "./read-secret.sh"`.
- `value_wo` needs Terraform 1.11 or OpenTofu 1.11. It accepts an ephemeral value, such as an ephemeral variable.
- With `value`, protect the state.
- For each secret, the state or the records also have a salted digest: see [When a secret changes](#when-a-secret-changes).
- nemo takes the value as it is, with its last newline. Write a file with `printf`, and not with `echo`.
- The provider block has no `value_wo`. It does not need it: the state never has the values of this block. Two things to know: `manifest`, which is in the state, has the names of the variables, the paths and the commands, so do not write a secret in a `command`. And a plan that you save with `-out` has the whole configuration: keep this file private.

## Where to give it

| Where | Who gets it | Also for a destroy |
|---|---|---|
| `credentials` of an installation | this installation | no |
| `credentials` of the stack | each installation whose bundle declares it | no |
| `credentials` of the provider block | the same, for all the stacks | **yes** |
| `installations.NAME.credentials` of the provider block | the installations with this name, in all the stacks | **yes** |

If a secret is in several places, the first of these wins:

1. the installation, in the resource;
2. `installations.NAME`, in the provider block;
3. the stack;
4. `credentials`, in the provider block.

An uninstall only has the secrets of the provider block, not those of the resource. If a bundle needs a secret to uninstall, such as the token of an API, give it in the provider block:

```terraform
provider "nemo" {
  credentials = {
    dns-token = {
      env = "DNS_TOKEN"
    }
  }
}
```

It is the same for what is not called a destroy, but is one:

- a replacement, such as after a new name or with `-replace`, only has the secrets of the provider block to uninstall;
- if you remove an installation from the configuration, its own `credentials` go with it. If it needs one to uninstall, give it to the stack or in the provider block first.

If the secret is a parameter, give it in `parameters` of the provider block. Do the same for an output of an `external` installation that a bundle needs to uninstall, unless it is given with `value`.

`terraform destroy` first makes a normal plan, which reads the secrets of the resource and the bundles in their registry. If one of them no longer exists, run `terraform destroy -refresh=false`: it skips this plan, and only uses the state and the provider block.

## When a secret changes

nemo keeps a salted digest of each secret, and not the secret. It is in the state, or in the records if you set `records`. Who reads it can try values until one matches: a long password is safe, a PIN is not. For a short secret, set `value_wo_version` or `parameters_wo_version`: nemo then keeps this version, and no digest.

If the value changes, the next plan upgrades the installations that use it, even if the source is the same. A command that prints another value each time, such as a new token, gives an upgrade at each apply.

To decide yourself when it changes, set `value_wo_version`. The installations are then upgraded when this version changes, and not when only the value changes:

```terraform
        database-password = {
          value_wo         = var.database_password
          value_wo_version = "2"
        }
```

Do not write `ignore_changes = all`, or the name of an attribute that contains a `value_wo` or a `parameters_wo`. Terraform then hides the value from the plan: the plan removes it, and the apply is refused. Name precise attributes instead:

```terraform
  lifecycle {
    ignore_changes = [
      installations["api"].version,
    ]
  }
```

## Secret parameters

The state has the values of `parameters`, and errors and logs can show them, even if the variable is sensitive. Put a secret parameter in `parameters_wo`:

```terraform
    api = {
      version = "1.4.0"
      parameters = {
        log-level = "info"
      }
      parameters_wo = {
        webhook-url = var.webhook_url
      }
    }
```

## What the state still has

- `outputs` and `records_json` have the outputs of the bundles in clear, even the sensitive ones.
- If you set `records`, the outputs are in the records too: protect that location like a state.
- Plans and the state show the options of the drivers in `target.volumes`, `networks` and `volumes`: do not put a password there.
