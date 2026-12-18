# Changelog

## [0.4.0](https://github.com/zariel/motte/compare/v0.3.0...v0.4.0) (2026-12-18)


### Features

* **chart:** mount settings and rules from existing ConfigMaps ([7beb41e](https://github.com/zariel/motte/commit/7beb41eb5dc4cdd7f41fcabd464df30da7bbbc75))
* **chart:** render typed YAML settings and cleanup rules as TOML ([f9055b5](https://github.com/zariel/motte/commit/f9055b55b776b0276ec02f29d4fa860597a182ca))
* **chart:** support Deployment and pod annotations ([6b0c62a](https://github.com/zariel/motte/commit/6b0c62a0124e96a07491adf71f207ab1b1c68589))


### Bug Fixes

* **chart:** disable service account token mounting by default ([6b59417](https://github.com/zariel/motte/commit/6b59417b6d02d02d5e4dddab2931f3339db91604))

## [0.3.0](https://github.com/zariel/motte/compare/v0.2.0...v0.3.0) (2026-12-18)


### Features

* expose Seerr availability time to cleanup rules ([13044c1](https://github.com/zariel/motte/commit/13044c100d77536cd6dee02b20a66dac4ad2ed98))
* expose Sonarr's ended flag to show rules ([40a1c0e](https://github.com/zariel/motte/commit/40a1c0e425b0d10c21f8099d87e754755719f04d))
* identify viewers who finished every episode of a show ([66081dc](https://github.com/zariel/motte/commit/66081dc79137f76f4021ee91b77294293ee4f135))
* measure idle time since the latest completed play ([3f2d670](https://github.com/zariel/motte/commit/3f2d670f994f61b90853392c398c07291a347be1))


### Bug Fixes

* include server-wide episode history when listing is unsupported ([264e2ee](https://github.com/zariel/motte/commit/264e2ee1740d52fc9b2982e43f621e4c36e3fcbf))
* skip stale Miru targets during request lookup ([91d448c](https://github.com/zariel/motte/commit/91d448cede32851eb7da08b4fde7b7edebf69c19))

## [0.2.0](https://github.com/zariel/motte/compare/v0.1.0...v0.2.0) (2026-12-18)


### Features

* log skip reasons and per-scope decision counts ([4e83540](https://github.com/zariel/motte/commit/4e83540897a4ff2df2d465cac83bccc291b6d7be)), closes [#9](https://github.com/zariel/motte/issues/9)


### Bug Fixes

* identify the show behind active episode streams ([b24f4f2](https://github.com/zariel/motte/commit/b24f4f2bcb41e4dbb16cb9c8428600d9a1849a6e)), closes [#3](https://github.com/zariel/motte/issues/3)
* include playback on unavailable show keys ([bef36df](https://github.com/zariel/motte/commit/bef36dfcd66e58a5bdd27222a441d58ef9e76b09)), closes [#6](https://github.com/zariel/motte/issues/6)
* preserve grace and webhook receipts on item errors ([07258f7](https://github.com/zariel/motte/commit/07258f712eb5471b98ecda1cf9fb45788cb059eb)), closes [#4](https://github.com/zariel/motte/issues/4)
* read all inventories before cleanup ([015c31f](https://github.com/zariel/motte/commit/015c31fe6d04fc30f78fc32f4f455866ca2cdc59)), closes [#5](https://github.com/zariel/motte/issues/5)
* resolve shows through all provider IDs from Sonarr ([7aa9e10](https://github.com/zariel/motte/commit/7aa9e105c4faea49ed264784b1d778d92a02dd67)), closes [#2](https://github.com/zariel/motte/issues/2)
* skip conflicting deletion rules without failing the scan ([6dd01ad](https://github.com/zariel/motte/commit/6dd01ad25b7d96f128580c808e5e4946a22f8440)), closes [#8](https://github.com/zariel/motte/issues/8)

## 0.1.0 (2026-12-17)


### Features

* clean up media using Miru playback history ([020e028](https://github.com/zariel/motte/commit/020e028a43bbff518624f3e55f7e36b04b913fe6))
* group named cleanup rules in TOML files ([30cb52c](https://github.com/zariel/motte/commit/30cb52ca97f040e0e8a36cc878d79dc081ea3384))
