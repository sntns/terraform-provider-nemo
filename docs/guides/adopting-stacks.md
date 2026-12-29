---
page_title: "Adopting stacks"
subcategory: "Guides"
description: |-
  Import the stacks that exist: those of the nemo command, or of another configuration.
---

# Adopting stacks

An import needs the records of the stack in a shared location: a folder or a bucket. Without them, you can still import a stack by its name alone, but the next apply runs every installer again.

## A stack of the nemo command

By default, the `nemo` command keeps the records on the machine of its user. Put them in a shared location first. Add `records` to the manifest:

```yaml
schemaVersion: 1
name: shop
records: ./records
```

Then run `nemo up -f shop.yaml`: it moves them. This folder is relative to the manifest. In Terraform, it is relative to the folder where you run Terraform.

Write the resource with the same `records`, and an `import` block:

```terraform
import {
  to = nemo_stack.shop
  id = "shop,./records"
}

resource "nemo_stack" "shop" {
  name    = "shop"
  records = "./records"

  # The target and the installations of the manifest
}
```

`terraform plan` shows what the apply will do. An installation that is the same is not run again. Check the address of the Docker before you apply: the import does not know it, and nemo installs the stack on the Docker that it reaches.

Once the stack is imported, you can remove `records`: the next apply moves the records in the Terraform state.

## A stack in the state of another configuration

Its records are in that state. Set `records` there and apply. Then run `terraform state rm nemo_stack.shop` there, and import the stack here.

## All the stacks of a location

This needs Terraform 1.14 or later. In a file that ends in `.tfquery.hcl`:

```terraform
# The stacks whose records are in this bucket.
list "nemo_stack" "all" {
  provider         = nemo
  include_resource = true

  config {
    records = "s3://shop-deployments/records?region=eu-west-1"
  }
}
```

```shell
terraform query -generate-config-out=stacks.tf
```

`stacks.tf` has a resource and an `import` block for each stack. Before you **plan**:

- check the bundles: who can write the records chooses them, and a plan already runs those that can give their status;
- complete the configuration. It does not have the address of the Docker, the secrets, nor everything that the manifest says.

## Before you destroy

An import does not read the configuration, so the state does not say where the stack is installed. Apply once after an import. Before that, a destroy is refused.
