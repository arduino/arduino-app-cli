# Arduino App CLI

## Installation requiremets

`arduino-app-cli` experience is strictly tied to Arduino hardware and software, so some limitation prevent a more general installation. In particulat the cli should only be run from an user with id `1000` that is part of `arduino`, `sysupgrade`, and `docker` group.

During the .deb installation, the package will check if an user with uid `1000` exist, if exist the required groups are set otherwise a new `arduino` user with id 1000 is created and added to the `docker`, `sysupgrade` and `arduino` group.

## Container image references

Image availability is checked against the board's Docker engine using Docker's
reference resolution. An image without a tag, such as `viktoruj/ping_pong`, refers
to `viktoruj/ping_pong:latest`. If that image is already local, it satisfies the
app's readiness check and is not downloaded again during preparation.
Use an explicit version tag or digest when you need a specific image version.

## Bricks that build their container

A brick compose service with `build:` is built at every app start, and a relative
`context` is the brick folder. The build uses the legacy builder of the Docker engine,
not BuildKit: BuildKit-only Dockerfile syntax, such as `RUN --mount` or heredocs, fails.
A release build refuses an app with such a brick. A start with `--no-prepare` does not
build: it uses the image of the last build, and fails if there is none.

## Bricks of an App

The `app brick` commands change the Bricks that an App lists in its `app.yaml`. Only `app brick config` changes a release, and only its secret variables.

- `app brick new APP NAME` creates the files of a local Brick in the `bricks/` folder of the App. The id of the Brick is the name in lower case, with `_` in place of each group of other characters, e.g. `My Sensor` gives `my_sensor`. The name cannot contain `.` or `:`. The command does not add the Brick to the App.
- `app brick add APP BRICK_ID[@VERSION]` adds a local, built-in or third-party Brick to the App. Only a third-party Brick can be pinned to a version. A third-party Brick is not installed: `app start` installs it.
- `app brick remove APP BRICK_ID` removes the Brick from the `app.yaml` of the App. The folder of a local Brick stays, so `app brick add` can add it again.
- `app brick config APP BRICK_ID` sets the variables and the model of a Brick that the App lists.

## Third-party Bricks in Apps

An App can use third-party Bricks from the bricks index, listed in its `app.yaml` as described in the [App specification](app-specification.md#third-party-bricks).

- `app new --bricks` accepts third-party Bricks as `ID`, or as `ID@VERSION` to pin a version, e.g. `app new my-app -b acme:weather@1.2.0`. The Bricks are not installed and not looked up in the bricks index: `app start` installs them, and fails if a Brick or its version does not exist.

- `app start` installs the Bricks that are not installed yet, from the bricks index saved on the board. It never updates the index: it fails if the index was never downloaded, or if it does not list a Brick or its version yet. See [Bricks index](#bricks-index) for when the index is updated.
- `app start --no-prepare` never accesses the network: it fails if a Brick is not installed.
- The Python code of the App imports a third-party Brick by its namespace and name, e.g. `from acme.weather import Weather` for the Brick `acme:weather`: `app start` mounts the Python package of each Brick in the App container.
- Releases do not ship third-party Bricks: building a release pins each unpinned one, in the `app.yaml` of the release, to the latest installed version if it supports the target board, and otherwise to the latest version in the bricks index that supports it, which the build installs. A pinned version must support the target board, otherwise the build fails. Preparing the release on the board (`app install`, `app start`, or the prepare endpoint of the API) installs the pinned versions that are missing, and fails if the bricks index no longer lists one of them; `app start --no-prepare` fails if one is not installed.

### Bricks index

The bricks index is published as a compressed tar archive (`.tar.bz2`) that contains
`brick-index.json` and its detached GPG signature `brick-index.json.sig` at its root; other
files in the archive are ignored. The index must be signed by Arduino: an index without a
valid signature is rejected, keeping the saved one.

Set `ARDUINO_APP_CLI__BRICKS_INDEX_SKIP_SIGNATURE_VERIFICATION=true` to use an unsigned
index, e.g. during development.

The index is saved on the board. It is downloaded when it is missing, broken or older than
one hour by:

- the start of the daemon;
- the API request that lists the bricks (`GET /v1/bricks`);
- `brick search`.

If that update fails, the saved index is used. `brick update-index` always downloads it.

## Environment Variables

The following environment variables are used to configure Arduino App CLI:

| Environment Variable                           | Default Value                                           | Description                                                                                                                                                                                          |
| ---------------------------------------------- | ------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `ARDUINO_APP_CLI__APPS_DIR`                    | `/home/arduino/ArduinoApps`                             | Path to the directory where Arduino Apps created by the user are stored                                                                                                                              |
| `ARDUINO_APP_CLI__DATA_DIR`                    | `/var/lib/arduino-app-cli`                              | Path to the directory where internal data is stored (examples, assets, properties)                                                                                                                   |
| `ARDUINO_APP_BRICKS__CUSTOM_MODEL_DIR`         | `$HOME/.arduino-bricks/models`                          | Path to the directory where custom AI models are stored                                                                                                                                              |
| `ARDUINO_APP_CLI__ALLOW_ROOT`                  | `false`                                                 | Allow running `arduino-app-cli` as root (**Not recommended to set to true**)                                                                                                                         |
| `ARDUINO_APP_CLI__REQUIRED_RUNTIMES`           | `arduino-router:arduino-router,arduino-cloud-connector` | Comma separated list of host units whose socket is bind-mounted into the App containers, each in the form `<unit>[:<group>]` where the optional group is added to the container to access the socket |
| `ARDUINO_APP_CLI__PLATFORM_VERSION_CONSTRAINT` | `<2.0.0-0`                                              | Semver constraint that limits the version of the Arduino platform installed and offered as an update                                                                                                 |
| `LIBRARIES_API_URL`                            | `https://api2.arduino.cc/libraries/v1/libraries`        | URL of the external service used to search Arduino libraries                                                                                                                                         |
| `DOCKER_REGISTRY_BASE`                         | `ghcr.io/arduino/`                                      | Docker registry used to pull docker images                                                                                                                                                           |
| `DOCKER_PYTHON_BASE_IMAGE`                     | `app-bricks/python-apps-base:<RUNNER_VERSION>`          | Tag of the Docker image for the Python runner                                                                                                                                                        |

## Directory Structures

Examples of user-defined Arduino Apps stored under the `ARDUINO_APP_CLI__APPS_DIR` folder.

```
├── my-first-app
│   ├── app.yaml
│   ├── README.md
│   ├── python
│   │    └── main.py
│   ├── sketch
│   │    ├── sketch.ino
│   │    └── sketch.yaml
|   └──  .cache/       # Temporary files and dependencies of the App
└── my-second-app
    ├── app.yaml
    ├── python
        └── main.py
```

Examples of the `assets` and the builtin `examples` stored under the `ARDUINO_APP_CLI__DATA_DIR` folder.

```
/var/lib/arduino-app-cli/
├── assets
│   └── 0.5.0                 # Version-specific assets
│       ├── bricks-list.yaml  # Available bricks
│       ├── models-list.yaml  # Available models
│       └── ...
├── bootloader_burned.flag
├── brick-index.json          # Bricks index, from `brick update-index`
├── brick-index.json.sig      # Signature of the bricks index
├── bricks
│   └── <namespace>
│       └── <name>
│           └── <version>     # Brick installed with `brick install`, removed with `brick uninstall`
├── default.app               # Default App
├── pipewire_linger.timestamp # PipeWire linger record
├── properties.msgpack        # Variable values
├── examples                  # Built-in App examples
│   ├── air-quality-monitoring
│   │   ├── app.yaml
│   │   ├── assets
│   │   ├── python
│   │   ├── README.md
│   │   └── sketch
│   ├── anomaly-detection
│   │   ├── app.yaml
│   │   ├── assets
│   │   ├── python
│   │   └── README.md
│   └── ...
```
