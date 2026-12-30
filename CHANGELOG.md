# Changelog

## [0.9.0](https://github.com/sntns/terraform-provider-nemo/compare/v0.8.2...v0.9.0) (2026-12-30)


### Features

* Remember the Docker that a stack left ([529649b](https://github.com/sntns/terraform-provider-nemo/commit/529649bc8083266c426b30bb755d74fcc88a9668))

## [0.8.2](https://github.com/sntns/terraform-provider-nemo/compare/v0.8.1...v0.8.2) (2026-12-29)


### Bug Fixes

* Deploy with nemo 0.23.3 ([bfd0681](https://github.com/sntns/terraform-provider-nemo/commit/bfd0681aa12399ddbb4a1c4babae46227cbc20f2))

## [0.8.1](https://github.com/sntns/terraform-provider-nemo/compare/v0.8.0...v0.8.1) (2026-12-29)


### Bug Fixes

* Deploy with nemo 0.23.2 ([e46accf](https://github.com/sntns/terraform-provider-nemo/commit/e46accf25889650263ca445f533a14c5b7ffeec7))

## [0.8.0](https://github.com/sntns/terraform-provider-nemo/compare/v0.7.3...v0.8.0) (2026-12-29)


### ⚠ BREAKING CHANGES

* this version does not read the states, the bundles and the configurations of version 0.7. Destroy each stack with version 0.7, without purge_on_destroy so that the volumes stay, build the bundles again with nemo 0.22 or later, then apply with this version. The guide "Upgrading to version 0.8" has the steps and the new attributes.

### Features

* Deploy with the new nemo, and describe the stacks as its manifest ([0773ee7](https://github.com/sntns/terraform-provider-nemo/commit/0773ee739672cfcd76722c778b8877b78071f73c))
* Read and list the stacks of a shared location, and set their networks and volumes ([e883095](https://github.com/sntns/terraform-provider-nemo/commit/e8830952ace71540d9023fa34c5279478f4b51cf))

## [0.7.3](https://github.com/sntns/terraform-provider-nemo/compare/v0.7.2...v0.7.3) (2026-12-18)


### Bug Fixes

* build with nemo 0.21.0, which keeps the records on the target to data ([4e2dfc1](https://github.com/sntns/terraform-provider-nemo/commit/4e2dfc113779dad1aece779d6fb9997d007dfa1b))
* take from the records on the target no source, address or bundle ([c014247](https://github.com/sntns/terraform-provider-nemo/commit/c014247dc51388601ea6c2bd626f60a51ee8e782))

## [0.7.2](https://github.com/sntns/terraform-provider-nemo/compare/v0.7.1...v0.7.2) (2026-12-14)


### Bug Fixes

* build with nemo 0.20.0, which keeps an image two repositories share ([1a1bdfb](https://github.com/sntns/terraform-provider-nemo/commit/1a1bdfb3a74c6a42e40bc3999fa5834685a22f79))

## [0.7.1](https://github.com/sntns/terraform-provider-nemo/compare/v0.7.0...v0.7.1) (2026-11-30)


### Bug Fixes

* build with nemo 0.18.2, which accepts on Swarm the restart a deploy.restart_policy sets ([f5036b7](https://github.com/sntns/terraform-provider-nemo/commit/f5036b714af2e6cdfad01a81c94f982458ccafcb))

## [0.7.0](https://github.com/sntns/terraform-provider-nemo/compare/v0.6.1...v0.7.0) (2026-11-30)


### Features

* after an install, remove the images of the stack's other versions from its machines ([b13749c](https://github.com/sntns/terraform-provider-nemo/commit/b13749cd619dbca0185917a7e1bfd301bc77d53a))

## [0.6.1](https://github.com/sntns/terraform-provider-nemo/compare/v0.6.0...v0.6.1) (2026-11-24)


### Bug Fixes

* a credential's new value no longer fails the apply on the stack's objects ([0aec26b](https://github.com/sntns/terraform-provider-nemo/commit/0aec26bea38c1a8bbe13939ef2b08207d2059cb6))
* a plan shows the objects a stack will have, and only those it adds or removes ([ca28659](https://github.com/sntns/terraform-provider-nemo/commit/ca286590c7df4a818e1c9aa2967accf0833d99f1))
* build with OpenTelemetry 1.47.0, which fixes GO-2026-6974 ([a5a0b69](https://github.com/sntns/terraform-provider-nemo/commit/a5a0b69340424f715517491ffe881d1d7b0f5009))

## [0.6.0](https://github.com/sntns/terraform-provider-nemo/compare/v0.5.1...v0.6.0) (2026-11-18)


### Features

* a stack's objects, each with the installations that use it, whether one or several ([ab0f942](https://github.com/sntns/terraform-provider-nemo/commit/ab0f942a70930f47b91413ac0b9620005ff94009))

## [0.5.1](https://github.com/sntns/terraform-provider-nemo/compare/v0.5.0...v0.5.1) (2026-11-18)


### Bug Fixes

* a stack's plan leaves out the installations of its shared objects ([51714f6](https://github.com/sntns/terraform-provider-nemo/commit/51714f60f17dc596387e320aba8f2ac833cf96e0))

## [0.5.0](https://github.com/sntns/terraform-provider-nemo/compare/v0.4.0...v0.5.0) (2026-11-10)


### Features

* an installation provided outside the stack, which gives its outputs ([ea9c0b4](https://github.com/sntns/terraform-provider-nemo/commit/ea9c0b4afe82d3ed22113f4f5a6c69e8796352b2))
* run stacks with nemo 0.13.0, whose bundles give outputs to their dependants ([be5328c](https://github.com/sntns/terraform-provider-nemo/commit/be5328c2035cb8560bfc0bc84683115964b3a6a0))

## [0.4.0](https://github.com/sntns/terraform-provider-nemo/compare/v0.3.0...v0.4.0) (2026-11-04)


### Features

* plan an update when a credential's value changes behind its source ([5f92d5f](https://github.com/sntns/terraform-provider-nemo/commit/5f92d5f6eaeb6399b92cb774b16107ab1c246daf))

## [0.3.0](https://github.com/sntns/terraform-provider-nemo/compare/v0.2.0...v0.3.0) (2026-11-02)


### Features

* give an installation an override ([4edbaee](https://github.com/sntns/terraform-provider-nemo/commit/4edbaeecedd82ab814bd8568290b07c6c6b92e4a))

## [0.2.0](https://github.com/sntns/terraform-provider-nemo/compare/v0.1.0...v0.2.0) (2026-10-30)


### Features

* check the bundles a plan installs, before the apply ([c936e68](https://github.com/sntns/terraform-provider-nemo/commit/c936e6868814cf926c9993e40f56b9f2497f4ba6))
* find the stacks of a Docker with terraform query, and import them by identity ([78d235f](https://github.com/sntns/terraform-provider-nemo/commit/78d235f2ab0d5808dc882d884ebe75cb4a376634))
* give the Docker of the stacks once, on the provider ([a252150](https://github.com/sntns/terraform-provider-nemo/commit/a2521506f3ad07b686e42004b872db7b8248c86e))
* the data sources nemo_bundle and nemo_stack ([b77e3f5](https://github.com/sntns/terraform-provider-nemo/commit/b77e3f5e53d9fecbe1aef16913ee0b32f2bdc9a2))

## 0.1.0 (2026-10-29)


### Features

* deploy a bundle rebuilt at the same path, followed by content_hash ([7e7fdd0](https://github.com/sntns/terraform-provider-nemo/commit/7e7fdd0b0af53c48ec6fb37426a89edc96089c14))
* deploy, read, import and destroy a stack with nemo ([d99ce36](https://github.com/sntns/terraform-provider-nemo/commit/d99ce36640f875dea3005502405a678bb93a93ee))
* give a credential by value_wo, which neither the plan nor the state keeps ([c03008a](https://github.com/sntns/terraform-provider-nemo/commit/c03008ab68352a22f9f4985312e0da232346d7ff))
* import a stack nemo deployed, and bound its operations with timeouts ([a941662](https://github.com/sntns/terraform-provider-nemo/commit/a9416622e9d669c003210274afa68c18582453a1))
* read each part of a target's TLS from a source, as nemo's manifest does ([ee51386](https://github.com/sntns/terraform-provider-nemo/commit/ee51386e17556897d092a1c34bcc0209581e8924))
* read the records of a stack on the storage of its target's records type, with nemo 0.6.0 ([d0b86e6](https://github.com/sntns/terraform-provider-nemo/commit/d0b86e604ef32653f52c97921a72c70c095b0796))
* show the stack's manifest with its values redacted ([6f72474](https://github.com/sntns/terraform-provider-nemo/commit/6f72474386adace8af615d0421092bae2352a190))
* the schema of nemo_stack, before its actions ([30a8e16](https://github.com/sntns/terraform-provider-nemo/commit/30a8e164ec21156e585bcd00dd53f547a5e2e78e))
* write the manifest's paths absolute, from where Terraform runs ([925c1c8](https://github.com/sntns/terraform-provider-nemo/commit/925c1c83a519a4615fa7c941671bf194b330df10))


### Bug Fixes

* record an apply that its timeouts cut short, with nemo 0.5.1 ([b2112c0](https://github.com/sntns/terraform-provider-nemo/commit/b2112c0198d8c2592e5360eb09ec3c9e75b5ea6e))
