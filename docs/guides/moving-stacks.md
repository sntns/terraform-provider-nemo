---
page_title: "Moving and removing stacks"
subcategory: "Guides"
description: |-
  Change the Docker of a stack, remove its volumes, and forget a stack whose machine no longer exists.
---

# Moving and removing stacks

nemo knows a Docker by its own identity, such as `swarm k2x9`, and not by its address. The attribute `installed_on` has it. So another address of the same Docker is a simple update.

## To another Docker

What happens depends on where you change the address:

| You change | Terraform |
|---|---|
| `target.host` or `target.context` of the resource | **replaces** the stack: it uninstalls it from the former Docker, then installs it on the new one |
| `host` or `context` of the provider block | **installs** the stack on the new Docker, and leaves it on the former one |

In both cases:

- **The data does not move.** The volumes of the new Docker are empty. Those of the former one stay there, unless `remove_volumes_on_destroy` is true and the stack is replaced. Copy the data first.
- The stack stops during a replacement, because it is uninstalled first.

After a change of the provider block, the plans warn that the stack is still on the former Docker. nemo still knows what is there: if you set the former address back and apply, it continues from there. Terraform does not uninstall it. To do it, `records` must be set, so that the `nemo` command can read them. Write the attribute `manifest` in a file, then:

```shell
nemo down -f shop.yaml --host ssh://deploy@old.example.com --target swarm:k2x9
```

With a context instead of a host, write `--context` instead of `--host`.

A destroy only uninstalls the stack from the last Docker, with what is on no Docker, such as a bucket, even if the stack on the former Docker still uses it. The state then forgets the former one. The plan warns of both.

If `target` of the resource gives a Docker that the stack left this way, this is an update too: the stack is already there.

### The plan refuses the move

- **The stack already exists on the new Docker.** Give another name, or import the existing stack.
- **`records` changes too.** Change `records` first and apply, then change the address in the provider block.
- **An installation is on no Docker**, such as a bundle that creates a bucket. A replacement would remove the bucket, then create an empty one. Follow the error: it says how to move through the provider block.

### The address comes from another resource

If the same apply creates the new machine, its address is not known in the plan. nemo then checks that the bundles exist, but not that they can be installed, nor that the stack does not exist there, and warns. If the create fails, the former stack is already uninstalled. To have these checks, create the machine first:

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

With the import, nemo still knows what is on no Docker, such as a bucket. It only uninstalls it with the last Docker of the stack, so also make it forget the one that is gone, by the identity that `installed_on` had. Do the same for a machine that the stack left before it disappeared. If the resource has no `records`, first set it and apply:

```shell
nemo stack rm shop --target swarm:k2x9 --records RECORDS --force
```

## Remove the volumes too

A destroy leaves the volumes: the next install finds the data again. To remove them:

1. set `remove_volumes_on_destroy = true`;
2. apply, because a destroy reads this value in the state;
3. run `terraform destroy`.

!> With this value, everything that destroys the resource removes the data: a new name, another Docker, `terraform taint`, `-replace`. The plan warns, except for a resource that is already tainted, and nothing else stops it. Only set it before the destroy.

## Limits

- Do not use `create_before_destroy`. If the name and the Docker stay the same, as with `-replace`, the stack still exists and the create is refused.
- The TLS files of the provider block are used for every `tcp://` host. During a move between two hosts, both need to accept them.
- The address in the provider block must be the same in the plan and in the apply. If it changes each time, such as the free port of an ephemeral tunnel, Terraform stops with "Provider produced inconsistent final plan": give the tunnel a fixed port.
- If you change `target.orchestrator` on the same Docker, the stack is replaced too.
- If a bundle changes in the registry between the plan and the apply, under the same tag, Terraform stops with "Provider produced inconsistent final plan" or "the stack changed since the plan". Plan again.
- If an installation becomes unhealthy between the plan and the apply, Terraform also stops with "Provider produced inconsistent final plan". Plan again.
- If a network is no longer used after an apply, the next apply removes it.
