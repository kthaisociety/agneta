# Changelog

## 1.0.0 (2026-12-23)


### Features

* Add JSON schema for agent interview output ([#2](https://github.com/kthaisociety/agneta/issues/2)) ([9c9035a](https://github.com/kthaisociety/agneta/commit/9c9035aa39fc12dadb3d6ef08fe47bad1321c92c))
* Add local Postgres and the initial reports schema ([#7](https://github.com/kthaisociety/agneta/issues/7)) ([c72344f](https://github.com/kthaisociety/agneta/commit/c72344f77b59966789affe608ec959dfc464c7ba))
* agneta-harvest interview skill; first draft ([#5](https://github.com/kthaisociety/agneta/issues/5)) ([4f706a0](https://github.com/kthaisociety/agneta/commit/4f706a0c0d2bce6c5ab9545635084ff4b00676a9))
* apply the database migrations at startup (IT-131) ([#14](https://github.com/kthaisociety/agneta/issues/14)) ([2d6815a](https://github.com/kthaisociety/agneta/commit/2d6815aa6677d3556da28bfa0cfe354be0e5393d))
* Claude signs in through agneta with a fake identity-service (IT-125) ([#11](https://github.com/kthaisociety/agneta/issues/11)) ([cb80908](https://github.com/kthaisociety/agneta/commit/cb80908731de1682901342ea2fd7061c160387c5))
* Connect to Postgres at startup and fail fast if it is unreachable ([#10](https://github.com/kthaisociety/agneta/issues/10)) ([bbb3fa4](https://github.com/kthaisociety/agneta/commit/bbb3fa41d9c7dc97104205592e82f7fa5b268f25))
* Keep sign-ins in Postgres, with AIS-style test identities ([#18](https://github.com/kthaisociety/agneta/issues/18)) ([32a3a6c](https://github.com/kthaisociety/agneta/commit/32a3a6c37f31b3331aae4d1664bb68009a4c0bd5))
* Run a Go MCP server with environment config, /health and a validating submit_report tool ([#4](https://github.com/kthaisociety/agneta/issues/4)) ([ffcf882](https://github.com/kthaisociety/agneta/commit/ffcf8823c0f3eede4027f8ff0785592c35ec8c6d))
* Store valid reports and their records in Postgres ([#12](https://github.com/kthaisociety/agneta/issues/12)) ([cb92ab3](https://github.com/kthaisociety/agneta/commit/cb92ab3af0cff59ce04542be6d8bc98d7413951b))


### Bug Fixes

* Updated skill to read permissions from schema.json ([#8](https://github.com/kthaisociety/agneta/issues/8)) ([224475e](https://github.com/kthaisociety/agneta/commit/224475e77c5d3c125fcf3ef6dc048e70ad86df26))
