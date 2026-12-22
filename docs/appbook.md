# Appbook: the app and brick API without a board

`pkg/appbook` serves the part of the daemon's HTTP API that edits apps and bricks, with no board and no Docker. App Lab uses it on the desktop, in its own process, and in the browser, compiled to WebAssembly (`GOOS=js GOARCH=wasm`). The routes, the requests and the JSON are the daemon's: a client written for the daemon works on appbook for the routes below.

> [!IMPORTANT]
> Appbook only creates, reads, edits and deletes apps and bricks on disk. It does not run anything: it cannot start, stop, restart or build an app, read its logs, or tell whether it runs. To run an app, use the daemon on a board.

## Usage

```go
import "github.com/arduino/arduino-app-cli/pkg/appbook"

handler, err := appbook.New(appbook.Config{
	AppsDir: "/home/user/ArduinoApps",       // the apps the user edits
	DataDir: "/home/user/.arduino-app-cli", // examples, releases, default app, catalog
	Version: "0.14.1",                      // the python runner whose bricks catalog is served
})
if err != nil {
	return err
}
http.ListenAndServe("localhost:8800", handler) // or call handler.ServeHTTP in process
```

`New` checks the configuration before it serves anything, and returns an error when:

- `AppsDir` or `DataDir` is empty, or not a valid path;
- `Version` is empty;
- the bricks catalog of `Version`, `DataDir/assets/<Version>/bricks-list.yaml`, is missing.

`AppsDir` and `DataDir` are two separate folders, and neither path starts the other: use `apps` and `data`, not `apps` and `apps-data`.

Appbook never reads environment variables: everything it needs comes from `Config`.

## What appbook serves

| Area           | Routes                                                                                                                                                                               |
| -------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Apps           | `GET /v1/apps`, `POST /v1/apps`, `GET`/`PATCH`/`DELETE /v1/apps/{appID}`, `POST /v1/apps/{appID}/clone`, `GET /v1/apps/{appID}/export`, `POST /v1/apps/import`                       |
| Bricks of apps | `GET`/`POST /v1/apps/{appID}/bricks`, `GET`/`PUT`/`PATCH`/`DELETE /v1/apps/{appID}/bricks/{brickID}`, `POST /v1/apps/{appID}/bricks/{brickID}/rename`                                |
| Bricks         | `GET /v1/bricks`, `GET /v1/bricks/{brickID}`, and the third-party bricks: `PUT /v1/bricks/{brickID}` installs one from the bricks index, `DELETE /v1/bricks/{brickID}` uninstalls it |
| Other          | `GET /v1/config`, `GET /v1/examples`                                                                                                                                                 |

The install of a brick answers with a stream of Server-Sent Events, as on the daemon: the `http.ResponseWriter` must implement `http.Flusher`.

## What appbook does not serve

Everything that needs a board or Docker stays on the daemon:

- **Running apps:** start, stop, restart, logs, app events, exposed ports, prepare.
- **Releases:** install and build of an app release.
- **AI models:** list, install and delete of models.
- **The board:** version, system update, resources, properties, serial monitor, libraries.

## How it differs from the daemon

- **Status:** no app ever ran, so every app is `uninitialized`. `GET /v1/apps?status=running` returns no app.
- **Bricks:** the bricks are the ones of the catalog for every board. A brick that needs a model only on some boards (`model_by_boards`) answers `require_model: false` and has no default model.
- **Examples:** only the common examples are served, not the ones of each board.
- **Third-party bricks:** installing or uninstalling a brick only downloads or deletes its files: no container image is pulled or removed, and a brick is never "in use".
- **Browser:** a third-party brick cannot be installed. The archives of the bricks are GitHub release assets, and GitHub does not send the CORS header the browser needs to read them. On the desktop the install works.
- **Panics:** the daemon recovers from a panic in a handler; appbook does not. Wrap the handler if your host must survive one, and in the browser a panic stops the whole module.
