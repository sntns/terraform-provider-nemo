---
page_title: "Moving and removing stacks"
subcategory: "Guides"
description: |-
  Change the Docker of a stack, remove its volumes, and forget a stack whose machine no longer exists.
---

# Moving and removing stacks

nemo knows a Docker by its own identity, such as `swarm k2x9`, and not by its address. So another address of the same Docker is a simple update.

## To another Docker

What happens depends on where you change the address:

| You change | Terraform |
|---|---|
| `target.host` or `target.context` of the resource | **replaces** the stack: it uninstalls it from the former Docker, then installs it on the new one |
| `host` or `context` of the provider block | **installs** the stack on the new Docker, and leaves it on the former one |

In both cases:

- **The data does not move.** The volumes of the new Docker are empty. Those of the former one stay there, unless `remove_volumes_on_destroy` is true and the stack is replaced. Copy the data first.
- The stack stops during a replacement, because it is uninstalled first.

After a change of the provider block, a warning of the plan says what stays on the former Docker. If you do not want to keep it there, do not apply: set the former address again, destroy, then change the address. After the apply, nemo no longer knows what is on the former Docker: you must remove its services, networks and volumes by hand.

### The plan refuses the move

- **The stack already exists on the new Docker.** Give another name, or import the existing stack.
- **An installation is on no Docker**, such as a bundle that creates a bucket. A replacement would remove the bucket, then create an empty one. Follow the error: it says how to move through the provider block.

### The address comes from another resource

If the same apply creates the new machine, its address is not known in the plan. nemo cannot then check that the stack does not exist there, and warns. To have this check, create the machine first:

```shell
terraform apply -target=RESOURCE_OF_THE_MACHINE
terraform apply
```

## The machine no longer exists

Plans and destroys fail, because the Docker does not answer. If you are sure that it is gone, make Terraform forget the stack, then apply with the new address:

```shell
terraform state rm nemo_stack.shop
terraform import nemo_stack.shop 'shop,RECORDS'   # only if records is set
terraform apply
```

With the import, nemo still knows what is on no Docker, such as a bucket.

## Remove the volumes too

A destroy leaves the volumes: the next install finds the data again. To remove them:

1. set `remove_volumes_on_destroy = true`;
2. apply, because a destroy reads this value in the state;
3. run `terraform destroy`.

!> With this value, everything that destroys the resource removes the data: a new name, another Docker, `terraform taint`, `-replace`. Terraform gives no other warning. Only set it before the destroy.

## Limits

- Do not use `create_before_destroy`. If the name and the Docker stay the same, as with `-replace`, the stack still exists and the create is refused.
- The TLS files of the provider block are used for every `tcp://` host. During a move between two hosts, both need to accept them.
- If you change `target.orchestrator` on the same Docker, the stack is replaced too.
- If a bundle changes in the registry between the plan and the apply, under the same tag, Terraform stops with "Provider produced inconsistent final plan" or "the stack changed since the plan". Plan again.
- If a network is no longer used after an apply, the next apply removes it.
