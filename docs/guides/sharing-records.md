---
page_title: "Sharing the records"
subcategory: "Guides"
description: |-
  Put the records of a stack in a folder or a bucket, to read them from another configuration or with the nemo command.
---

# Sharing the records

The records say what nemo installed: for each installation, the bundle, the parameters, the outputs and the last runs.

By default, they are in the Terraform state, in `records_json`. This is enough if one configuration manages the stack. Put them somewhere else if:

- another configuration needs the outputs of the stack, and must not read the whole state;
- you want to use `nemo status`, or `nemo installation runs`, on a stack that Terraform installs;
- both Terraform and the `nemo` command must be able to deploy the stack.

## In a bucket

```terraform
resource "nemo_stack" "shop" {
  name    = "shop"
  records = "s3://shop-deployments/records?region=eu-west-1"

  # ...
}
```

nemo adds the name of the stack: the file is `records/shop/stack.json`. It finds the access keys as the AWS tools do, such as in `AWS_ACCESS_KEY_ID` and `AWS_SECRET_ACCESS_KEY`. For a store that is not AWS, add its address: `?region=us-east-1&endpoint=https://minio.example.com&use_path_style=true`.

Two clients cannot change the stack at once. For this lock, the store must respect the header `If-None-Match` on a write, as AWS S3 does. A store that ignores it gives no lock, and nemo cannot see it.

## In a folder

`records = "./records"` is relative to the folder where Terraform runs. The path starts with `./`, `../` or `/`.

~> **Protect the records like a Terraform state.** Who can read them reads the outputs of the bundles, even the sensitive ones. Who can write them chooses what a destroy runs on the Docker, with the secrets of the provider block.

If you add or change `records` later, the next apply moves the records there.

## Read a stack from another configuration

```terraform
# A stack that another configuration installs, with its records in the same bucket.
data "nemo_stack" "shop" {
  name    = "shop"
  records = "s3://shop-deployments/records?region=eu-west-1"
}

output "api_version" {
  value = data.nemo_stack.shop.installations["api"].version
}

output "database_url" {
  value     = data.nemo_stack.shop.outputs["database"]["url"]
  sensitive = true
}
```

The [data source](../data-sources/stack) only reads the records. It does not connect to the Docker.

## Use the nemo command

`manifest` has the stack as the `nemo` command reads it:

```terraform
output "manifest" {
  value     = nemo_stack.shop.manifest
  sensitive = true
}
```

```shell
terraform output -raw manifest > shop.yaml
nemo status -f shop.yaml
nemo logs -f shop.yaml
```

The manifest has no secret. If the configuration gives a value itself, with `value` or `value_wo`, the manifest names an environment variable that you must set before a command that needs it.

If you do not set `records`, `nemo logs` works, but `nemo status` cannot say what is installed: the state has the records.

nemo does not know that Terraform manages the stack. If `records` is set and you run `nemo up`, the next `terraform plan` shows the difference. If it is not set, do not run `nemo up`: nemo then has other records than Terraform.
