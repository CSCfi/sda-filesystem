# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Calendar Versioning](https://calver.org/).

## [Unreleased]

## [2026.12.0] - 2026-12-15

### Changed

- after the end of each update, the kernel gets notified of the nodes that have changed or have been deleted
- the filesystem memory in C is not setup until the init operation, ensuring that C memory does not need to be freed if the program interrupts before the filesystem has been mounted
- the Go code in the `filesystem` package has been reorganized into several different files to better reflect the role of each section
- an object's ETag is what is primarily used to check if an object has changed in the S3 storage
- (users) update logs and text in UI to include vice project manager (#92)
- (users) if listing buckets or objects produces an error when updating filesystem, keep the old metadata unless the error indicates definitively that the data is no longer accessible to the user
- (users) filesystem can be updated even when files are in use. In GUI, the user is asked to confirm if they are sure they want to update in such cases.
- run unit tests twice in CI
- the way the nodes are saved in C. Instead of a single array where the nodes are sorted in a certain way, each node has its own location in memory that does not change across filesystem updates. The fuse can access the node directly by extracting the node's memory address from its inode number (#86)
- switch to using low level libfuse (#88)
- use `uuid` package from standard Go library
- replace abandoned `python-lorem` with `Faker`
- use `JF_IDENTITY_TOKEN` in `push-dev` instead of `JF_CONFIG`,
- get CI secrets from Vault

### Fixed

- delete whitelisted keys even if fuse was not unmounted by `filesystem.UnmountFilesystem()`
- (users) the error toast in GUI now shows the proper error message under the title
- fetch default mount point before user can proceed to AccessPage
- data races that occurred when GUI reloaded in dev mode
- authenticate `pnpm` against Artifactory npm registry in renovate `postUpgradeTasks`

### Added

- (users) exported objects get added to the filesystem automatically (#87)
- information about object exports is sent in batches via a unix socket to the filesystem (#87)
- CI job `test-asan` which helps detect memory bugs in C

### Removed

- (users) user input commands `update` and `clear` in CLI. Use SIGUSR2 to update filesystem

## [2026.9.0] - 2026-09-28

### Added

- ubuntu 22 to the list of dev pushes
- CI jobs for `black`, `pylint`, and `shellcheck`. Modify code to meet their standards.
- build-info metadata to releases
- a separate scan job in CI
- CI jobs are retried twice
- `push` stage in CI
- run `test` job in default branch as well in the hopes that this will give us access to a coverage badge
- interrupt non-tag CI pipelines when new commits are pushed
- CI job that validates renovate config

### Fixed

- put webkit 2.41 back to ubuntu 24 instead of 22 which was accidentally moved in the previous CI runner refactoring
- allows the program to run on Ubuntu 22 Findata VMs that don't have `CLAMAV_SOCKET` defined (#89)
- pull krakend-api-gateway images from `sds-docker` instead of `sds-oci`
- in CI, cache `.pnpm_store` instead of `node_modules`
- the dependency of CI jobs that caused caches to not be found for some unknown reason
- prevent `install-deps` CI jobs from running at the same time
- pull `krakend` and `krakend-test-database` images from OCI registry

### Changed

- pull `docker-keystone-swift` image from Artifactory
- use `uv` to pull Python dependencies via Artifactory
- configure `pnpm` to use registries from Artifactory. Authentication requires an `.npmrc` file, which is now pulled from Vault with the rest of the secrets.
- split CI job `build-artifacts` into `build-cli-artifacts` and `build-gui-artifacts`
- use a watch in audit and scan CI jobs
- use env `JF_CONFIG_READ_ONLY` in non-push jobs
- use proper versions for CI images
- split build and push steps in CI into separate jobs

### Removed

- CI audit jobs
- output of licenses in audit and scan commands in CI
- caching in CI
- `GOCACHE` definition from CI

## [2026.6.1] - 2026-06-26

### Changed

- do not run other CI jobs if `install-deps` failed
- use Debian version of ClamAV image since it supports arm64
- always include Makefile flag `--always-make` so that targets do not have to be added to the `PHONY` list

### Fixed

- (admins) added missing link to CLI for Ubuntu 22 in the releases page for subsequent releases
- seek possible request body back to beginning if client.Do() has to be retried
- `krakend-db` health check since the DB string was empty when running with only profile 'krakend'
- use wget instead of curl in `krakend` health check now that curl is no longer available

## [2026.6.0] - 2026-06-01

### Added

- audit also pnpm dependencies in CI

### Fixed

- (users) update client certificates for test terminal-proxy
- use env `ARTIFACTORY_URL` instead of `ARTIFACTORY_SERVER` in CI when uploading releases
- do not include expired certificates in HTTP client

## [2026.5.2] - 2026-05-28

### Security

- use Artifactory registry for pnpm in both development and CI jobs
- in `Makefile`, ensure developer has env `GOPROXY` defined
- use Docker registry in Artifactory as the source for all images

### Fixed

- in `tsconfig.json`, update `moduleResolution` to `bundler` now that value `Node` is deprecated
- do not include upx flag when running `wails dev`
- the definition of `IS_UBUNTU_24_04` in Makefile
- in dev-tools, switch to using `joserfc` after `authlib` was deprecated
- the appearance of the toast that informs users that unmounting has failed

### Added

- prevent renovate from updating Docker image version for Ubuntu

## [2026.5.1] - 2026-05-11

### Fixed

- location of `wails` command in CI jobs

## [2026.5.0] - 2026-05-11

### Added

- upload a test GUI binary in CI job `build-dev`
- Cobertura report to artifacts that will show in the `Changes` tab which Go lines are covered by tests
- total unit test coverage visible in merge requests
- unit test reports visible directly in merge requests with JUnit
- caching for Go and pnpm in CI jobs

### Fixed

- Makefile target `wails_update` now works even when the `wails` command does not exist in the first place
- data race when closing GUI application
- all unit tests can now be run in CI since they are no longer run as root

### Removed

- redundant image references in `docker-compose.yml`
- warning notification in GUI that tells the user that they are exporting to a new bucket (#69)
- Github actions

### Changed

- update text in GUI for when user chooses filesystem location and when filesystem has been mounted (#71)
- GUI cannot be closed before unmounting succeeds (#72)

## [2026.4.1] - 2026-04-21

### Changed

- use verb `update` instead of `refresh` when referencing the action of recreating the content of the filesystem
- do not call `IsValidOpen()` at all if running on Linux
- send information to frontend from `api` package via functions and not channels
- create directories with `0744` permissions to help copying (#67)

### Fixed

- in macOS, filter out the pids with `c` suffix when determining if files are being used

### Added

- `-race` flag back in the `wails dev` command now that the newest Go version has fixed the segmentation violation
- show a toast message to user in GUI when session has expired after Data Gateway has been initialized (#68)

## [2026.4.0] - 2026-04-02

### Fixed

- adjust `FilesOpen()` to work in Ubuntu 24 like it worked in Ubuntu 22, i.e., do not prevent refresh due to open directories
- protect `nodes` array from being accessed when it is uninitialized
- `postUpgradeTasks` after renovate update changed behaviour

### Changed

- updated csc-ui to v3
- rename `make requirements` as `make setup`
- file permissions to `0644` so that copied files are writable. Files are not modifiable in filesystem, though (#65)
- use a fixed version of `wails` when building images in CI job and have renovate take care of updating version

### Added

- `pnpm-workspace.yaml` that can be used to, e.g., override dependency versions and define a minimum release age
- footer to first window in UI to show which binary version is in use (#63)

## [2026.3.3] - 2026-03-26

### Changed

- include the SD Apply service in S3 endpoints when needed
- (users) if a object no longer exist when clearing path, hide the object from the user
- if a file has offset -2, it is to be hidden from the user
- do not fetch file header versions in batch during initialization (#62)

### Fixed

- fetching non-existent segments bucket when running `clear <path>` command locally, since `docker-keystone-swift` returns `InvalidBucketName`, not `NoSuchBucket`, when bucket does not exist
- the fields under `customManagers` in `renovate.json`

## [2026.3.2] - 2026-03-17

### Fixed

- programs like LibreOffice can read files now that fuse has `attr_timeout=0`

### Added

- manual job in merge requests that will upload a CLI binary to Artifactory so that it can be tested in a VM
- configs to renovate.json so that the `Dockerfile` for the `data-gateway` image gets proper Go updates

## [2026.3.1] - 2026-03-16

### Added

- C flag `FUSE_DARWIN_ENABLE_EXTENSIONS=0`

### Fixed

- prevent AWS S3 client from introducing trailing checksums in uploaded objects (#59)
- when building `data-gateway` container, compile binary in Ubuntu 24.04 as the Go images now use a Debian version that has a incompatible `libfuse` version

### Changed

- update libfuse version to 3.18
- update to use libfuse API v3.18
- use libfuse3 for macOS

## [2026.3.0] - 2026-03-12

### Fixed

- running target `run_profiles` was not including environment variables from `.env.static` when running in `findata` profile
- (users) checkbox selection in GUI now works (#54)
- remove `-race` flag from `wails dev` since there is currently a bug in Go that causes a segmentation violation

### Changed

- make the content of `configuration.json` modifiable during development with environment variables
- determine the behavior of how Findata objects are uploaded based on the configuration file from KrakenD
- (users) better error logs for when unmounting fails or when existing bucket has invalid name
- simplify rules in CI jobs
- use the Epouta IP address of a new VM during development since the old VM is to be deleted

### Removed

- unnecessary query parameters from whitelist requests

## [2026.2.0] - 2026-02-17

### Added

- redis container in docker compose for KrakenD cache

### Changed

- pull images in docker compose via Artifactory when possible
- instead of deleting a whitelisted key immediately after request, have the whitelisted keys be valid until Data Gateway is shut down
- store possible file ID in the `header` struct instead of the object name so it can be used during header retrieval
- have all timeouts be defined by `configuration.json` from KrakenD
- do not get actual headers during setup but instead just the latest file versions. Actual file header if fetched before file is opened (#49)

### Removed

- (users) `requestTimeout` argument from CLI

### Fixed

- parsing error response from KrakenD since `json.Unmarshal` does not return an error if there are fields missing from the response

## [2025.11.4] - 2025-11-26

### Changed

- use Go version from `go.mod` in Github Actions
- cache key no longer includes the project for SD Connect objects
- trim file extension `.c4gh` from object names when sending them to Findata
- repositories have custom type `api.Repo`
- (users) updated `README.md` with up-to-date information regarding GUI and CLI installation in linux (#42)
- Use SD Connect bucket as bucket during Findata upload. It will be overridden in KrakenD with Findata bucket
- renamed `findata-creds` container to `admin-creds`
- (users) export table will list objects without the `.c4gh` extension
- (users) the export file dialog allows the selection of multiple files
- Makefile defaults to bash shell
- while exporting files in GUI, object existence is checked with S3 instead of traversing the filesystem
- client certificates are not fetched from Vault but from Gitlab secure files

### Fixed

- increased nginx timeout so that `terminal-proxy` container does not interfere with development
- after the removal of internal URLs, the test Vault was used in situations where the local Vault was supposed to be used
- export table showing `no data` after the last item in a page was removed (#45)
- data races in tests
- the destination to where the binaries are copied under `desktop/`

### Added

- (users) SD Apply support
- when listing SD Apply objects, save their file IDs and send them in the `id` query parameter when requesting file content
- Base64 encode SD Apply bucket names for S3 requests
- if an SD Apply bucket is an URL, remove the scheme before showing it to the user
- SD Apply data is also generated when testing locally
- (admins) the option for env `OVERRIDE_PROXY_URL` with which the fixed port in Ubuntu 22 binaries can be overridden
- (users) support for shared buckets
- (users) Email and journal number are mandatory metadata when exporting from Findata VMs
- save user email from `/profile` response
- (admins) env `CLAMAV_SOCKET` which is required for Findata projects
- developing with Findata projects requires command `socat` to redirect Unix socket connections to `clamav` TCP socket
- a Unix socket is created under `$HOME/.clamav` when developing with Findata projects
- `clamav` container under profile `findata` that can be contacted via a TCP socket at port 3310
- in GUI, the user is shown an alert if a virus has been found (#37)
- send file chunks to `clamd` when reading them in a Findata project (#37)
- (users) a warning log if client certificates have expired
- (users) CLI can export multiple files and folders with one call
- (users) support for uploading folders (#10,#30)

### Removed

- Windows-related code
- (users) old deployment documentation files `DEPLOYMENT.md` and `docs/linux-setup.md` (#42)
- project name from the Findata object name when exporting to CESSNA

## [2025.7.3] - 2025-07-24

### Changed

- update Github workflows
- update CI to use `golanci-lint` v2 (#31)
- (users) the two CLI binaries are combined into one CLI with subcommands `import` and `export`
- CI will release one CLI binary and two GUI binaries, one for Ubuntu 24 and one for Ubuntu 22

### Added

- (admins) binaries for Ubuntu 24 are called `data-gateway-cli-amd64-<version>` and `data-gateway-gui-amd64-<version>`, while for Ubuntu 22 they are called `data-gateway-cli-22-amd64-<version>` and `data-gateway-gui-22-amd64-<version>`
- binaries for Ubuntu 22 have the port of the proxy URL overwritten by a value predefined at build time
- copies of the binaries are placed under `sds-generic-local/desktop` in Artifactory

## [2025.7.2] - 2025-07-18

### Added

- Binaries are built with ldflags `-w` and `-s`
- Makefile target `wails_update` that automatically updates old wails version before running the GUI binary
- automated version number updating procedure
- macro `RENOVATE` that is enabled during `postUpgradeTasks` so that code builds during `wails generate module`
- `postUpgradeTasks` creates a dummy `fuse3.pc` file for pkg-config

### Removed

- URL encoding bucket name as it will happen in KrakenD
- references to internal URLs in project files. However, Gitlab links still remain intact
- (users) text fields during file export no longer have spell check
- Github releases
- `krakend-db` no longer requires project type for env `DB_PROJECTS`

### Changed

- address to Vault needs to be separately exported by the developer
- when user's session has expired, the GUI shows a warning toast that informs the user that they have to log out of SD Desktop and log in again

### Fixed

- a data race that occurred during filesystem initialization
- drop area no longer changes size during drag event
- proxy URL value in `Setup()` is explicitly defined as an empty string so that `getAPIEndpoints()` works after GUI refresh

## [2025.7.1] - 2025-07-10

### Fixed

- (users) Fixed drag and drop export (#38)

## [2025.7.0] - 2025-07-07

### Added

- (admins) env `CONFIG_ENDPOINT`, which is used to fetch the static `configuration.json` file from KrakenD
- an example `configuration.json` that can be used during development
- send object unencrypted also to CESSNA if project type is not `default` (#34)
- `findata-creds` container that enables `krakend` container to have mocked Findata EC2 credentials
- during local development, the CESSNA endpoint is defined as the `keystone-swift` S3 endpoint. The objects are however sent to the admin project.
- during local development, the env `IS_FINDATA` can be used to inform `mockauth` if the project has type `findata`
- the certificates for mTLS are embedded into the binary in the build stage of the CI pipeline
- mTLS for all PUT/POST/DELETE calls related to uploading objects, thus forcing the user to use GUI/Airlock CLI, which contain the necessary certificates
- Add lint and format check job to CI (#28)
- Add eslint (#26)
- (users) test if chosen mount point can be unmounted in case previous runtime failed to unmount directory
- (users) log level `trace` that shows logs from libfuse
- `go mod vendor` to `jf audit` pipeline to pre-emptively handle changing checksums in upstream package repos
- run `wails generate module` in renovate `postUpgradeTasks`

### Changed

- (users) Update export page (#32)
- (users) Updated login page (#29)
- S3 timeout is separate from the regular http timeout, determined by the timeout value in the `configuration.json` (#18)
- the KrakenD endpoints are determined from a `configuration.json` file that is fetched from env `CONFIG_ENDPOINT` during startup (#18)
- Findata objects are encrypted with the project public key
- project assumed to have either `findata` or `default` project type
- all references to SD Submit in code are now using SD Apply
- the way decrypted body size is calculated for encrypted files with no headers
- (users) files can only be uploaded via Data Gateway GUI or the Airlock CLI
- (users) uploaded files have a size limit of 5 TiB
- (users) objects uploaded to SD Connect are encrypted with the project-specific key
- large objects are uploaded in separate chunks of at least 128MiB
- airlock gets all user info from KrakenD and is no longer dependent on files in VM
- data export uses AWS S3
- Updated csc-ui to 2.3.4 (#25)
- (users) password is no longer required
- imported files are decrypted locally
- data import uses AWS S3
- binaries now work with the current KrakenD setup
- refactored the code to use libfuse instead of cgofuse
- (users) Updated service description text on login card (#22)
- replacing field `skip-pkg-cache` with `skip-cache` for `golangci-lint-action` in GitHub workflow

### Fixed

- (users) data import should be faster than before
- (users) `_segments` containers are hidden
- wails does not exit due to unmounting
- wails install in renovate

### Removed

- (users) Findata-related arguments from the airlock CLI
- (admins) support for Windows. Will be hopefully added back later

## [2024.6.0] - 2024-06-07

### Fixed

- GUI no longer crashes after update signal was changed to SIGUSR2

## [2024.05.0] - 2024-05-03

### Removed

- golang experimental package, because `slices` and `maps` are part of standard library as of `go 1.21`

## [2024.03.1] - 2024-03-20

### Changed

- bump version to `2024.03.1`

### Fixed

- github releases pipelines for GUI build

## [2024.03.0] - 2024-03-20

### Fixed

- UI showing white screen in GPU flavoured VMs

### Changed

- bump package to `2024.03.0`

## [2024.02.2] - 2024-02-13

### Changed

- In SD Apply, `FilePath` key is used to create subdirectories in the filesystem.

## [2024.02.1] - 2024-02-06

### Added

- gitlab releases

### Changed

- Updated dependencies

## [2024.02.0] - 2024-02-06

### Changed

- Chaged to calendar versioning

## [2.2.1]

### Changed
- Now macOS uses `fuser` to check if files are open, and Windows uses handle.exe.

## [2.2.0] 

### Changed
- Remove the spinner above the toggle for SD Connect when logging in

### Added
- Enable listing more than 10000 objects in bucket with `marker` query parameter
- In CLI, the `clear <path>` command clears the cache for all files under `path`

### Fixed
- Recover buttons after failed refresh in GUI
- SD Submit changed code so that `ready` state is now lower case, make use of `strings.EqualFold` 
for checking case insensitivity
- Checks envs before terminal state because the state might not be available

## [v2.1.6] 2023-08-04

### Fixed
- github actions updating pnpm

## [v2.1.5] 2023-07-27

### Changed
- Fix checksum calculation for files that need to be encrypted before exporting

## [v2.1.4] 2023-07-04

### Changed
- sign releases for windows

## [v2.1.3] 2023-06-02

### Changed
- Prevent logs from freezing UI by adding them at discrete intervals.

## [v2.1.2] 2023-05-15

### Changed
- Updated dependencies

## [v2.1.1] 2023-05-03

### Changed
- Mdi icons are taken from @mdi/font so that they work without internet.

## [v2.1.0] 2023-04-26

### Added
- User can update the filesystem by sending the SIGUSR1 signal to the process. Does not work for Windows.

## [v2.0.2] 2023-04-11

### Changed

- Update pnpm dependencies
- switch to pnpm v8

### Added

- dependabot for pnpm
- `csc-ui-vue` and deprecated `csc-ui-vue-directive`

## [v2.0.0] 2023-03-22

### Changed

- Refactor GUI to use Wails
- Renamed:
  - `SD Connect` to `SD-Connect` in the filesystem
  - `SD Apply` to `SD-Apply` in the filesystem
- In GUI, user can choose to access SD Connect, SD Apply or both.
- User has the option to login to SD Connect in export tab if they had originally only chosen SD Apply.

### Added

- `-project` parameter, which can be used to override the SD Connect project in the VM
- `-sdapply` parameter, which indicates the user only wants to access SD Apply

## [v1.4.1] - 2023-01-09

### Changed

- Update packages

## [v1.4.0] - 2022-12-02

### Changed
- `crypt4gh` function `NewCrypt4GHWriterWithoutPrivateKey` now uses list of public keys
- refactor packages to introduce more restictive linting (consistent camelCase vars, use of `switch`, fix formatting issues)

### Added
- Option to input airlock password from environment variable
- `CSC_USERNAME` and `CSC_PASSWORD` as options to set credentials for fuse layer

### Fixed
- Uploading mistakenly returned error for unencrypted files

## [v1.3.0] - 2022-11-18

### Changed
- User no longer chooses which repositories they wish to access, rather Data Gateway tries to access all of them after user has given their CSC credentials.
- small updates to UI components
- updated github actions to golang versions 1.18 and 1.19
  - github actions use newer syntax for getting tag name
  - add airlock cli to artifacts built in a release
- deprecated ioutils in code

### Added
- User can export files to SD Connect using the UI or command line if they are the project manager

### Fixed
- binary for linux needs to contain libQt5QuickShapes.* added that to the release
- fixed dependency for building properly on all OS

## [v1.2.2] - 2022-05-05

### Fixed
- Thumbnail generation was preventing users from updating filesystem. On Linux, this is not an issue anymore. On macOS and Windows, file browsers are not allowed to open/read files altogether.

## [v1.2.1] - 2022-04-21

### Fixed
- Cache overflow bug

## [v1.2.0] - 2022-04-20

### Changed
- Adjusting to changes in the SD Connect and SD Submit APIs
- small updates to UI

### Added
- User is able to filter logs in the UI
- Filesystem can be manually updated after mount. In the command line version, the user must type 'update' to update fuse. Update will not occur if there are files in use. Cache is cleared when updating

## [v1.1.0] - 2022-03-28

### Changed
- Renamed:
  - `SD-Submit` to `SD Apply` in the UI and logs
  - `SD-Connect` to `SD Connect` in the UI and logs
- Disable buttons in the UI if the required envs are missing
- improve error message shown to the user

## [v1.0.0] - 2022-03-04

### Changed
- github action for golangci-lint bumped to v1.44
- GUI has a new look
- `README.md` update with details regarding SD-Submit
- SD-Connect Proxy API reference documentation updated
- Project rebranded as Data Gateway

### Added
- run unit tests in github actions
- filesystem supports SD-Submit service
- SD-Submit API Reference documentation
- windows build and release via github actions

### Fixed
- gosec204 issue with `exec.Command` by processing to string the user input
- filter user input in logs

## [v0.1.0] - 2021-11-03
### Added
- SDA-Filesystem GUI (Graphical User Interface based on QT) and CLI (Command Line Interface) that is aimed to work with SD-Connect service.
- unit tests
- github action for golangci-lint
- github action for releasing to linux and darwin system

[Unreleased]: https://gitlab.ci.csc.fi/sds-dev/sd-desktop/sda-filesystem/compare/2026.12.0...HEAD
[2026.12.0]: https://gitlab.ci.csc.fi/sds-dev/sd-desktop/sda-filesystem/compare/2026.9.0...2026.12.0
[2026.9.0]: https://gitlab.ci.csc.fi/sds-dev/sd-desktop/sda-filesystem/compare/2026.6.1...2026.9.0
[2026.6.1]: https://gitlab.ci.csc.fi/sds-dev/sd-desktop/sda-filesystem/compare/2026.6.0...2026.6.1
[2026.6.0]: https://gitlab.ci.csc.fi/sds-dev/sd-desktop/sda-filesystem/compare/2026.5.2...2026.6.0
[2026.5.2]: https://gitlab.ci.csc.fi/sds-dev/sd-desktop/sda-filesystem/compare/2026.5.1...2026.5.2
[2026.5.1]: https://gitlab.ci.csc.fi/sds-dev/sd-desktop/sda-filesystem/compare/2026.5.0...2026.5.1
[2026.5.0]: https://gitlab.ci.csc.fi/sds-dev/sd-desktop/sda-filesystem/compare/2026.4.1...2026.5.0
[2026.4.1]: https://gitlab.ci.csc.fi/sds-dev/sd-desktop/sda-filesystem/compare/2026.4.0...2026.4.1
[2026.4.0]: https://gitlab.ci.csc.fi/sds-dev/sd-desktop/sda-filesystem/compare/2026.3.3...2026.4.0
[2026.3.3]: https://gitlab.ci.csc.fi/sds-dev/sd-desktop/sda-filesystem/compare/2026.3.2...2026.3.3
[2026.3.2]: https://gitlab.ci.csc.fi/sds-dev/sd-desktop/sda-filesystem/compare/2026.3.1...2026.3.2
[2026.3.1]: https://gitlab.ci.csc.fi/sds-dev/sd-desktop/sda-filesystem/compare/2026.3.0...2026.3.1
[2026.3.0]: https://gitlab.ci.csc.fi/sds-dev/sd-desktop/sda-filesystem/compare/2026.2.0...2026.3.0
[2026.2.0]: https://gitlab.ci.csc.fi/sds-dev/sd-desktop/sda-filesystem/compare/2025.11.4...2026.2.0
[2025.11.4]: https://gitlab.ci.csc.fi/sds-dev/sd-desktop/sda-filesystem/compare/2025.7.3...2025.11.4
[2025.7.3]: https://gitlab.ci.csc.fi/sds-dev/sd-desktop/sda-filesystem/compare/2025.7.2...2025.7.3
[2025.7.2]: https://gitlab.ci.csc.fi/sds-dev/sd-desktop/sda-filesystem/compare/2025.7.1...2025.7.2
[2025.7.1]: https://gitlab.ci.csc.fi/sds-dev/sd-desktop/sda-filesystem/compare/2025.7.0...2025.7.1
[2025.7.0]: https://gitlab.ci.csc.fi/sds-dev/sd-desktop/sda-filesystem/compare/2024.6.0...2025.7.0
[2024.6.0]: https://gitlab.ci.csc.fi/sds-dev/sd-desktop/sda-filesystem/-/compare/2024.05.0...2024.6.0
[2024.05.0]: https://gitlab.ci.csc.fi/sds-dev/sd-desktop/sda-filesystem/-/compare/2024.03.1...2024.05.0
[2024.03.1]: https://gitlab.ci.csc.fi/sds-dev/sd-desktop/sda-filesystem/-/compare/2024.03.0...2024.03.1
[2024.03.0]: https://gitlab.ci.csc.fi/sds-dev/sd-desktop/sda-filesystem/-/compare/2024.02.2...2024.03.0
[2024.02.2]: https://gitlab.ci.csc.fi/sds-dev/sd-desktop/sda-filesystem/-/compare/2024.02.1...2024.02.2
[2024.02.1]: https://gitlab.ci.csc.fi/sds-dev/sd-desktop/sda-filesystem/-/compare/2024.02.0...2024.02.1
[2024.02.0]: https://gitlab.ci.csc.fi/sds-dev/sd-desktop/sda-filesystem/-/releases/2024.02.0
