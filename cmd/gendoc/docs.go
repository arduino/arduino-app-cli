// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"log/slog"
	"net/http"
	"path"
	"reflect"
	"strings"

	"github.com/swaggest/jsonschema-go"
	"github.com/swaggest/openapi-go"
	"github.com/swaggest/openapi-go/openapi3"
	"go.bug.st/f"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"

	"github.com/arduino/arduino-app-cli/internal/api/handlers"
	"github.com/arduino/arduino-app-cli/internal/api/models"
	"github.com/arduino/arduino-app-cli/internal/appbook/httpapi"
	"github.com/arduino/arduino-app-cli/internal/orchestrator"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/appid"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricks"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricksindex"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/modelsindex"
	"github.com/arduino/arduino-app-cli/internal/update"
)

type Tag string

const (
	ApplicationTag Tag = "Application"
	BrickTag       Tag = "Brick"
	AIModelsTag    Tag = "AIModels"
	SystemTag      Tag = "System"
	Property       Tag = "Property"
	LibrariesTag   Tag = "Libraries"
)

var validTags = []Tag{ApplicationTag, BrickTag, AIModelsTag, SystemTag, LibrariesTag}

const downloadErrorCodesDoc = `- 'additional_resource_download_error_no_disk_space': a container, model or brick
  cannot be downloaded because the disk is full.
- 'additional_resource_download_error': a container, model or brick cannot be
  downloaded.
`

const startErrorCodesDoc = `
The other error codes are:
- 'another_app_running': another app is running or starting.
- 'app_not_compatible': a brick, model or required variable is not valid, or a
  required peripheral is not found.
- 'no_disk_space': the disk is full.
- 'INTERNAL_SERVER_ERROR': any other failure.
`

type Generator struct {
	reflector *openapi3.Reflector
}

func NewOpenApiGenerator(version string) *Generator {
	reflector := openapi3.NewReflector()
	reflector.Spec.Info.WithTitle("Arduino-App-Cli").WithVersion(version)
	reflector.Spec.Servers = append(reflector.Spec.Servers, openapi3.Server{
		URL:         "http://localhost:8800",
		Description: new("local server"),
	})

	reflector.Spec.Components = &openapi3.Components{}
	reflector.Spec.Components.Schemas = &openapi3.ComponentsSchemas{}
	reflector.Spec.Components.Schemas.WithMapOfSchemaOrRefValuesItem(
		"Status",
		openapi3.SchemaOrRef{
			Schema: &openapi3.Schema{
				UniqueItems: new(true),
				Enum:        f.Map(orchestrator.Status("").AllowedStatuses(), func(v orchestrator.Status) any { return v }),
				Type:        new(openapi3.SchemaTypeString),
				Description: new("Application status"),
				ReflectType: reflect.TypeOf(orchestrator.Status("")),
			},
		},
	)
	reflector.Spec.Components.Schemas.WithMapOfSchemaOrRefValuesItem(
		"PackageType",
		openapi3.SchemaOrRef{
			Schema: &openapi3.Schema{
				UniqueItems: new(true),
				Enum:        f.Map(update.PackageType("").AllowedStatuses(), func(v update.PackageType) any { return v }),
				Type:        new(openapi3.SchemaTypeString),
				Description: new("Package type"),
				ReflectType: reflect.TypeOf(update.PackageType("")),
			},
		},
	)
	reflector.Spec.Components.Schemas.WithMapOfSchemaOrRefValuesItem(
		"ModelStatus",
		openapi3.SchemaOrRef{
			Schema: &openapi3.Schema{
				UniqueItems: new(true),
				Enum:        f.Map(modelsindex.ModelStatus("").AllowedStatuses(), func(v modelsindex.ModelStatus) any { return v }),
				Type:        new(openapi3.SchemaTypeString),
				Description: new("Model status"),
				ReflectType: reflect.TypeOf(modelsindex.ModelStatus("")),
			},
		},
	)

	reflector.Spec.Components.Schemas.WithMapOfSchemaOrRefValuesItem(
		"ModelOrigin",
		openapi3.SchemaOrRef{
			Schema: &openapi3.Schema{
				UniqueItems: new(true),
				Enum:        f.Map(modelsindex.ModelOrigin("").AllowedOrigins(), func(v modelsindex.ModelOrigin) any { return v }),
				Type:        new(openapi3.SchemaTypeString),
				Description: new("Where the model came from: \"curated\" is declared by the internal model list and installs from its id alone, \"user\" was downloaded from a source the caller supplied and needs that source again, \"edge-impulse-user-project\" was deployed from the caller's own Edge Impulse project."),
				ReflectType: reflect.TypeOf(modelsindex.ModelOrigin("")),
			},
		},
	)

	reflector.Spec.Components.Schemas.WithMapOfSchemaOrRefValuesItem(
		"BrickSource",
		openapi3.SchemaOrRef{
			Schema: &openapi3.Schema{
				UniqueItems: new(true),
				Enum:        f.Map(bricksindex.Source("").AllowedSources(), func(v bricksindex.Source) any { return v }),
				Type:        new(openapi3.SchemaTypeString),
				Description: new("Where the brick comes from: \"builtin\" ships with the cli, \"local\" is a brick of the app, \"index\" is from the remote bricks index."),
				ReflectType: reflect.TypeOf(bricksindex.Source("")),
			},
		},
	)

	ErrorResponseSchema := "#/components/schemas/ErrorResponse"

	reflector.Spec.Components.WithResponses(
		openapi3.ComponentsResponses{
			MapOfResponseOrRefValues: map[string]openapi3.ResponseOrRef{
				"BadRequest": {
					Response: &openapi3.Response{
						Description: "Bad Request",
						Content: map[string]openapi3.MediaType{
							"application/json": {
								Example: new(any(map[string]any{
									"details": "The request is invalid or missing required parameters.",
								})),
								Schema: &openapi3.SchemaOrRef{
									SchemaReference: &openapi3.SchemaReference{
										Ref: ErrorResponseSchema,
									},
								},
							},
						},
					},
				},
				"NotFound": {
					Response: &openapi3.Response{
						Description: "Not Found",
						Content: map[string]openapi3.MediaType{
							"application/json": {
								Example: new(any(map[string]any{
									"details": "The requested resource was not found.",
								})),
								Schema: &openapi3.SchemaOrRef{
									SchemaReference: &openapi3.SchemaReference{
										Ref: ErrorResponseSchema,
									},
								},
							},
						},
					},
				},
				"Conflict": {
					Response: &openapi3.Response{
						Description: "Conflict",
						Content: map[string]openapi3.MediaType{
							"application/json": {
								Example: new(any(map[string]any{
									"details": "There is a conflict with an existing resource.",
								})),
								Schema: &openapi3.SchemaOrRef{
									SchemaReference: &openapi3.SchemaReference{
										Ref: ErrorResponseSchema,
									},
								},
							},
						},
					},
				},
				"NoContent": {
					Response: &openapi3.Response{
						Description: "No Content",
						Content: map[string]openapi3.MediaType{
							"application/json": {
								Example: new(any(map[string]any{
									"details": "No content to return.",
								})),
								Schema: &openapi3.SchemaOrRef{
									SchemaReference: &openapi3.SchemaReference{
										Ref: ErrorResponseSchema,
									},
								},
							},
						},
					},
				},
				"PreconditionFailed": {
					Response: &openapi3.Response{
						Description: "Precondition Failed",
						Content: map[string]openapi3.MediaType{
							"application/json": {
								Example: new(any(map[string]any{
									"details": "The request is invalid.",
								})),
								Schema: &openapi3.SchemaOrRef{
									SchemaReference: &openapi3.SchemaReference{
										Ref: ErrorResponseSchema,
									},
								},
							},
						},
					},
				},
				"InternalServerError": {
					Response: &openapi3.Response{
						Description: "Internal Server Error",
						Content: map[string]openapi3.MediaType{
							"application/json": {
								Example: new(any(map[string]any{
									"details": "An unexpected error occurred.",
								})),
								Schema: &openapi3.SchemaOrRef{
									SchemaReference: &openapi3.SchemaReference{
										Ref: ErrorResponseSchema,
									},
								},
							},
						},
					},
				},
				"Unauthorized": {
					Response: &openapi3.Response{
						Description: "Unauthorized",
						Content: map[string]openapi3.MediaType{
							"application/json": {
								Example: new(any(map[string]any{
									"details": "Unauthorized access to the resource.",
								})),
								Schema: &openapi3.SchemaOrRef{
									SchemaReference: &openapi3.SchemaReference{
										Ref: ErrorResponseSchema,
									},
								},
							},
						},
					},
				},
				"InsufficientStorage": {
					Response: &openapi3.Response{
						Description: "Insufficient Storage",
						Content: map[string]openapi3.MediaType{
							"application/json": {
								Example: new(any(map[string]any{
									"details": "Insufficient storage to complete the request.",
								})),
								Schema: &openapi3.SchemaOrRef{
									SchemaReference: &openapi3.SchemaReference{
										Ref: ErrorResponseSchema,
									},
								},
							},
						},
					},
				},
				"ServiceUnavailable": {
					Response: &openapi3.Response{
						Description: "Service Unavailable",
						Content: map[string]openapi3.MediaType{
							"application/json": {
								Example: new(any(map[string]any{
									"details": "A resource the request needs is not available.",
								})),
								Schema: &openapi3.SchemaOrRef{
									SchemaReference: &openapi3.SchemaReference{
										Ref: ErrorResponseSchema,
									},
								},
							},
						},
					},
				},
				"Forbidden": {
					Response: &openapi3.Response{
						Description: "Forbidden",
						Content: map[string]openapi3.MediaType{
							"application/json": {
								Example: new(any(map[string]any{
									"details": "You do not have permission to access this resource.",
								})),
								Schema: &openapi3.SchemaOrRef{
									SchemaReference: &openapi3.SchemaReference{
										Ref: ErrorResponseSchema,
									},
								},
							},
						},
					},
				},
			},
		},
	)

	// Openapi-go automatically add as prefix the package name. We use this hook
	// to manually remove the pkg prefix.
	reflector.DefaultOptions = append(reflector.DefaultOptions,
		jsonschema.InterceptSchema(func(params jsonschema.InterceptSchemaParams) (stop bool, err error) {

			if params.Value.Type() == reflect.TypeOf(orchestrator.Status("")) {
				params.Schema.WithRef("#/components/schemas/Status")
				return true, nil
			}
			// We treat the orchestrator.ID as a string in the OpenAPI spec.
			if params.Value.Type() == reflect.TypeOf(appid.ID{}) {
				params.Schema.WithType(jsonschema.Type{
					SimpleTypes: new(jsonschema.String),
				})
			}

			if params.Value.Type() == reflect.TypeOf(update.PackageType("")) {
				params.Schema.WithRef("#/components/schemas/PackageType")
				return true, nil
			}
			if params.Value.Type() == reflect.TypeOf(modelsindex.ModelStatus("")) {
				params.Schema.WithRef("#/components/schemas/ModelStatus")
				return true, nil
			}
			if params.Value.Type() == reflect.TypeOf(modelsindex.ModelOrigin("")) {
				params.Schema.WithRef("#/components/schemas/ModelOrigin")
				return true, nil
			}
			if params.Value.Type() == reflect.TypeOf(bricksindex.Source("")) {
				params.Schema.WithRef("#/components/schemas/BrickSource")
				return true, nil
			}
			return false, nil
		}),
		jsonschema.InterceptDefName(func(t reflect.Type, defaultDefName string) string {
			caser := cases.Title(language.English)
			pkgName := caser.String(path.Base(t.PkgPath()))
			if s, found := strings.CutPrefix(defaultDefName, pkgName); found {
				return s
			}
			return defaultDefName
		}),
	)

	return &Generator{reflector: reflector}
}

func (g *Generator) GetDocs() *openapi3.Spec {
	return g.reflector.Spec
}

type OperationConfig struct {
	OperationId    string
	Method         string
	Path           string
	Parameters     any
	Request        any
	Description    string
	Summary        string
	Tags           []Tag
	PossibleErrors []ErrorResponse

	CustomSuccessResponse *CustomResponseDef
}

type CustomResponseDef struct {
	ContentType   string
	Description   string
	DataStructure any
	StatusCode    int
}
type ErrorResponse struct {
	StatusCode int    `json:"code"`
	Reference  string `json:"message"`

	// DataStructure, if not nil, is the body of an error that does not have the shape of the
	// shared responses: it is documented in place of Reference, with Description.
	DataStructure any    `json:"-"`
	Description   string `json:"-"`
}

func (g *Generator) InitOperations() {

	operations := []OperationConfig{
		{
			OperationId: "DeleteProperty",
			Method:      http.MethodDelete,
			Path:        "/v1/properties/{key}",
			Request: (*struct {
				ID string `path:"key" description:"property key."`
			})(nil),
			CustomSuccessResponse: &CustomResponseDef{
				ContentType:   "application/json",
				DataStructure: nil,
				Description:   "Successful response",
				StatusCode:    http.StatusNoContent,
			},
			Description: "Delete the property by the provided key.",
			Summary:     "Delete property by key",
			Tags:        []Tag{Property},
			PossibleErrors: []ErrorResponse{
				{StatusCode: http.StatusNotFound, Reference: "#/components/responses/NotFound"},
				{StatusCode: http.StatusBadRequest, Reference: "#/components/responses/BadRequest"},
				{StatusCode: http.StatusInternalServerError, Reference: "#/components/responses/InternalServerError"},
			},
		},
		{
			OperationId: "UpdateProperty",
			Method:      http.MethodPut,
			Path:        "/v1/properties/{key}",
			Parameters: (*struct {
				ID string `path:"key" description:"property key."`
			})(nil),
			Request: []byte{},
			CustomSuccessResponse: &CustomResponseDef{
				ContentType:   "application/octet-stream",
				DataStructure: []byte{},
				Description:   "Successful response",
				StatusCode:    http.StatusOK,
			},
			Description: "Update or create a new property.",
			Summary:     "Upsert property",
			Tags:        []Tag{Property},
			PossibleErrors: []ErrorResponse{
				{StatusCode: http.StatusNotFound, Reference: "#/components/responses/NotFound"},
				{StatusCode: http.StatusBadRequest, Reference: "#/components/responses/BadRequest"},
				{StatusCode: http.StatusInternalServerError, Reference: "#/components/responses/InternalServerError"},
			},
		},
		{
			OperationId: "GetProperty",
			Method:      http.MethodGet,
			Path:        "/v1/properties/{key}",
			Parameters: (*struct {
				ID string `path:"key" description:"property key."`
			})(nil),
			CustomSuccessResponse: &CustomResponseDef{
				ContentType:   "application/octet-stream",
				DataStructure: []byte{},
				Description:   "Successful response",
				StatusCode:    http.StatusOK,
			},
			Description: "Return a single property by the provided key.",
			Summary:     "Get property by key",
			Tags:        []Tag{Property},
			PossibleErrors: []ErrorResponse{
				{StatusCode: http.StatusNotFound, Reference: "#/components/responses/NotFound"},
				{StatusCode: http.StatusBadRequest, Reference: "#/components/responses/BadRequest"},
				{StatusCode: http.StatusInternalServerError, Reference: "#/components/responses/InternalServerError"},
			},
		},
		{
			OperationId: "GetPropertyKeys",
			Method:      http.MethodGet,
			Path:        "/v1/properties",
			CustomSuccessResponse: &CustomResponseDef{
				ContentType:   "application/json",
				DataStructure: models.PropertyKeysResponse{},
				Description:   "Successful response",
				StatusCode:    http.StatusOK,
			},
			Description: "Return the list of system properties.",
			Summary:     "Get system properties",
			Tags:        []Tag{Property},
			PossibleErrors: []ErrorResponse{
				{StatusCode: http.StatusInternalServerError, Reference: "#/components/responses/InternalServerError"},
			},
		},
		{
			OperationId: "getAppPorts",
			Method:      http.MethodGet,
			Path:        "/v1/apps/{appID}/exposed-ports",
			Request: (*struct {
				ID string `path:"appID" description:"application identifier."`
			})(nil),
			CustomSuccessResponse: &CustomResponseDef{
				ContentType:   "application/json",
				DataStructure: handlers.AppPortResponse{},
				Description:   "Successful response",
				StatusCode:    http.StatusOK,
			},
			Description: "Return all ports exposed by the given app.",
			Summary:     "Get app exposed ports",
			Tags:        []Tag{ApplicationTag},
			PossibleErrors: []ErrorResponse{
				{StatusCode: http.StatusPreconditionFailed, Reference: "#/components/responses/PreconditionFailed"},
				{StatusCode: http.StatusInternalServerError, Reference: "#/components/responses/InternalServerError"},
			},
		},
		{
			OperationId: "deleteApp",
			Method:      http.MethodDelete,
			Path:        "/v1/apps/{id}",
			Request: (*struct {
				ID string `path:"id" description:"application identifier."`
			})(nil),
			CustomSuccessResponse: &CustomResponseDef{
				Description: "Successful response",
				StatusCode:  http.StatusOK,
			},
			Description: "Remove the given app and all the resources it created",
			Summary:     "delete the app",
			Tags:        []Tag{ApplicationTag},
			PossibleErrors: []ErrorResponse{
				{StatusCode: http.StatusPreconditionFailed, Reference: "#/components/responses/PreconditionFailed"},
				{StatusCode: http.StatusBadRequest, Reference: "#/components/responses/BadRequest"},
				{StatusCode: http.StatusInternalServerError, Reference: "#/components/responses/InternalServerError"},
			},
		},
		{
			OperationId: "cloneApp",
			Method:      http.MethodPost,
			Path:        "/v1/apps/{id}/clone",
			Request:     httpapi.CloneRequest{},
			Parameters: (*struct {
				ID string `path:"id" description:"application identifier."`
			})(nil),
			CustomSuccessResponse: &CustomResponseDef{
				ContentType:   "application/json",
				DataStructure: orchestrator.CloneAppResponse{},
				Description:   "Successful response",
				StatusCode:    http.StatusCreated,
			},
			Description: "Clone an existing app, example or App Release, in a new one. It is possible to specify the new name and icon.",
			Summary:     "Creates a new app, from another app, example or App Release identified by ID.",
			Tags:        []Tag{ApplicationTag},
			PossibleErrors: []ErrorResponse{
				{StatusCode: http.StatusBadRequest, Reference: "#/components/responses/BadRequest"},
				{StatusCode: http.StatusNotFound, Reference: "#/components/responses/NotFound"},
				{StatusCode: http.StatusConflict, Reference: "#/components/responses/Conflict"},
				{StatusCode: http.StatusPreconditionFailed, Reference: "#/components/responses/PreconditionFailed"},
				{StatusCode: http.StatusInternalServerError, Reference: "#/components/responses/InternalServerError"},
			},
		},
		{
			OperationId: "stopApp",
			Method:      http.MethodPost,
			Path:        "/v1/apps/{id}/stop",
			Request: (*struct {
				ID string `path:"id" description:"application identifier."`
			})(nil),
			Description: "Stop the application and all it's dependecies. If the app contains a sketch it also remove it from the micro.",
			Summary:     "Stop an existing app/example",
			Tags:        []Tag{ApplicationTag},
			CustomSuccessResponse: &CustomResponseDef{
				ContentType:   "text/event-stream",
				DataStructure: "",
				Description: `A stream of Server-Sent Events (SSE) that notifies the progress.
The client will receive events formatted as follows:

**Event 'progress'**:
Contains a JSON object with the percentage of completion.
'event: progress'
'data: {"progress":0.25}'

**Event 'message'**:
Contains a JSON object with an informational message.
'event: message'
'data: {"message":"Stopping container..."}'

**Event 'error'**:
Contains a JSON object with the details of an error.
'event: error'
'data: {"code":"INTERNAL_SERVER_ERROR","message":"An error occurred during operation"}'
`,
			},
			PossibleErrors: []ErrorResponse{
				{StatusCode: http.StatusPreconditionFailed, Reference: "#/components/responses/PreconditionFailed"},
				{StatusCode: http.StatusInternalServerError, Reference: "#/components/responses/InternalServerError"},
			},
		},
		{
			OperationId: "startApp",
			Method:      http.MethodPost,
			Path:        "/v1/apps/{id}/start",
			Request: (*struct {
				ID      string `path:"id" description:"application identifier."`
				Verbose bool   `query:"verbose" description:"Return a verbose output. Default is false."`
			})(nil),
			Description: "Start the application and handles all the operation to start any dependecies. If the app contains a sketch it also flash it in the micro.",
			Summary:     "Start an existing app/example",
			Tags:        []Tag{ApplicationTag},
			CustomSuccessResponse: &CustomResponseDef{
				ContentType:   "text/event-stream",
				DataStructure: "",
				Description: `A stream of Server-Sent Events (SSE) that notifies the progress.
The client will receive events formatted as follows:

**Event 'progress'**:
Contains a JSON object with the percentage of completion.
'event: progress'
'data: {"progress":0.25}'

**Event 'message'**:
Contains a JSON object with an informational message.
'event: message'
'data: {"message":"Starting container..."}'

**Event 'error'**:
Contains a JSON object with the details of an error.
'event: error'
'data: {"code":"INTERNAL_SERVER_ERROR","message":"An error occurred during operation"}'

When the containers or models a start needs are not on the board, the error code
is 'not_prepared'. An app installed from a release is made ready with a prepare
(PUT /v1/apps/{appID}/prepare); otherwise the missing model must be installed
before the app is started again.
'data: {"code":"not_prepared","message":"the app is not prepared: the container \"...\" is not on the board"}'
` + startErrorCodesDoc,
			},
			PossibleErrors: []ErrorResponse{
				{StatusCode: http.StatusPreconditionFailed, Reference: "#/components/responses/PreconditionFailed"},
				{StatusCode: http.StatusInternalServerError, Reference: "#/components/responses/InternalServerError"},
			},
		},
		{
			OperationId: "restartApp",
			Method:      http.MethodPost,
			Path:        "/v1/apps/{id}/restart",
			Request: (*struct {
				ID      string `path:"id" description:"application identifier."`
				Verbose bool   `query:"verbose" description:"Return a verbose output. Default is false."`
				Force   bool   `query:"force" description:"Always stop and start the app, also when a fast restart in place is possible. Default is false."`
			})(nil),
			Description: "Restarts the application: stops it if it is running, then starts it again. If the app is not running, it is simply started. Fails if another app is running. The restart leverages Docker Compose and the Python launcher to perform a fast restart.",
			Summary:     "Restart an existing app/example",
			Tags:        []Tag{ApplicationTag},
			CustomSuccessResponse: &CustomResponseDef{
				ContentType:   "text/event-stream",
				DataStructure: "",
				Description: `A stream of Server-Sent Events (SSE) that notifies the progress.
The client will receive events formatted as follows:

**Event 'progress'**:
Contains a JSON object with the percentage of completion.
'event: progress'
'data: {"progress":0.25}'

**Event 'message'**:
Contains a JSON object with an informational message.
'event: message'
'data: {"message":"Starting container..."}'

**Event 'error'**:
Contains a JSON object with the details of an error.
'event: error'
'data: {"code":"INTERNAL_SERVER_ERROR","message":"An error occurred during operation"}'

When the containers or models the start needs are not on the board, the error code
is 'not_prepared'.
'data: {"code":"not_prepared","message":"the app is not prepared: the container \"...\" is not on the board"}'
` + startErrorCodesDoc,
			},
			PossibleErrors: []ErrorResponse{
				{StatusCode: http.StatusPreconditionFailed, Reference: "#/components/responses/PreconditionFailed"},
				{StatusCode: http.StatusInternalServerError, Reference: "#/components/responses/InternalServerError"},
			},
		},
		{
			OperationId: "buildApp",
			Method:      http.MethodPost,
			Path:        "/v1/apps/{appID}/build",
			Request: (*struct {
				ID           string `path:"appID" description:"application identifier."`
				BuildID      string `json:"build_id" description:"Optional build identifier. When set, the progress events published to the app build events stream are tagged with it, so a client can filter the stream down to this build."`
				Target       string `json:"target" description:"Target defaults to the board running the build."`
				ReleaseLabel string `json:"release_label" description:"ReleaseLabel is an optional label the user attaches to the release. It is stored in the manifest as it is given."`
				Notes        string `json:"notes" description:"Notes is the release note, markdown, and goes in the manifest as it is given."`
				IncludeData  bool   `json:"include_data" description:"IncludeData ships the data folder of the app, at the root of the archive."`
			})(nil),
			Description: "Build the application into a release archive: the app built for one board, with the compiled sketch, the python environment and the compose files. The response stays open while the build runs: its last part is the release archive, or the build error. Progress is reported in the response and on the app build events stream.",
			Summary:     "Build an app into a release archive",
			Tags:        []Tag{ApplicationTag},
			CustomSuccessResponse: &CustomResponseDef{
				ContentType:   "multipart/mixed",
				DataStructure: []byte{},
				Description: `A multipart response, open while the build runs.

**Heartbeat parts** ('Content-Type: text/plain'):
Empty, sent every 15 seconds to keep the connection alive.

**Progress parts** ('Content-Type: application/json'), with the same 'event' names as the build events stream:
'{"event":"progress","name":"python environment","progress":20}'
'{"event":"message","message":"building the python environment"}'

**Last part**, one of:
- 'Content-Type: application/gzip': the release archive.
- 'Content-Type: application/json': the build failed.
'{"event":"error","code":"INTERNAL_SERVER_ERROR","details":"An error occurred during operation"}'

The status is always 200 once the build has started.
A response without the closing boundary is incomplete: discard the archive.

Requests rejected before the build starts return a regular 400, 412 or 500.`,
				StatusCode: http.StatusOK,
			},
			PossibleErrors: []ErrorResponse{
				{StatusCode: http.StatusPreconditionFailed, Reference: "#/components/responses/PreconditionFailed"},
				{StatusCode: http.StatusInternalServerError, Reference: "#/components/responses/InternalServerError"},
				{StatusCode: http.StatusBadRequest, Reference: "#/components/responses/BadRequest"},
			},
		},
		{
			OperationId: "buildAppEvents",
			Method:      http.MethodGet,
			Path:        "/v1/apps/build/events",
			Description: "Stream the progress of every build of every app as Server-Sent Events. Each event carries the 'build_id' it belongs to, so a client can filter the stream down to a single build it triggered.",
			Summary:     "Stream every app's build events",
			Tags:        []Tag{ApplicationTag},
			CustomSuccessResponse: &CustomResponseDef{
				ContentType:   "text/event-stream",
				DataStructure: "",
				Description: `A stream of Server-Sent Events (SSE) that notifies the progress of every build of every app.
Each event carries the 'build_id' it belongs to, so the client can filter by build.
The client will receive events formatted as follows:

**Event 'progress'**:
Contains a JSON object with the percentage of completion.
'event: progress'
'data: {"build_id":"abc","name":"python environment","progress":0.25}'

**Event 'message'**:
Contains a JSON object with an informational message.
'event: message'
'data: {"build_id":"abc","message":"building the python environment..."}'

**Event 'done'**:
Contains a JSON object with the built release facts.
'event: done'
'data: {"build_id":"abc","name":"user:my-app","target":"unoq"}'

**Event 'error'**:
Contains a JSON object with the details of an error.
'event: error'
'data: {"build_id":"abc","code":"INTERNAL_SERVER_ERROR","message":"An error occurred during operation"}'
`,
			},
			PossibleErrors: []ErrorResponse{
				{StatusCode: http.StatusInternalServerError, Reference: "#/components/responses/InternalServerError"},
			},
		},
		{
			OperationId: "installApp",
			Method:      http.MethodPut,
			Path:        "/v1/apps/install",
			Request: (*struct {
				File []byte `form:"file" description:"The release archive (.ard). Must be built for this board." validate:"required"`
			})(nil),
			Parameters: (*struct {
				Prepare bool `query:"prepare" description:"After the install, download the containers and models the release needs to run. Any value other than the literal string 'true' (including an empty value or omitting the parameter) is treated as false."`
			})(nil),
			CustomSuccessResponse: &CustomResponseDef{
				ContentType:   "text/event-stream",
				DataStructure: "",
				Description: `A stream of Server-Sent Events (SSE) that notifies the progress.
The client will receive events formatted as follows:

**Event 'progress'**:
Contains a JSON object with the percentage of completion.
'event: progress'
'data: {"name":"containers","progress":25}'
A model download also carries its bytes, named after the model.
'data: {"name":"yolox-object-detection","progress":60,"current":1048576,"total":4194304}'

**Event 'message'**:
Contains a JSON object with an informational message.
'event: message'
'data: {"message":"downloading..."}'

**Event 'done'**:
Contains a JSON object with the installed app.
'event: done'
'data: {"id":"dXNlcjpteS1yZWxlYXNl","name":"my-release","release":"my-release-20270101","target":"unoq"}'

**Event 'error'**:
Contains a JSON object with the details of an error.
'event: error'
'data: {"code":"INTERNAL_SERVER_ERROR","message":"An error occurred during operation"}'

The error code is one of:
- 'app_archive_rejected': the file is not a valid release archive.
- 'app_yaml_invalid': the release manifest or the app.yaml is missing or invalid.
- 'app_not_compatible': the release is for another board, or needs a newer cli.
- 'app_already_exists': the release is already installed.
- 'extraction_error': the archive cannot be extracted, a full disk included.
- 'no_disk_space': the disk is full.
- 'INTERNAL_SERVER_ERROR': any other failure.
With prepare=true, a release that is installed can also fail with:
` + downloadErrorCodesDoc + `
A failure before the stream opens is an HTTP error. Its code is 'no_disk_space'
when the disk has no room for the upload, or 'generic_error' for another failure
to save it.
`,
			},
			Description: "Installs a release archive as a new app in the releases dir. The release must be built for this board, and it is read only. If prepare is true, it also downloads the containers and models the release needs to run.",
			Summary:     "Installs an app from a release archive",
			Tags:        []Tag{ApplicationTag},
			PossibleErrors: []ErrorResponse{
				{StatusCode: http.StatusBadRequest, Reference: "#/components/responses/BadRequest"},
				{StatusCode: http.StatusInternalServerError, Reference: "#/components/responses/InternalServerError"},
			},
		},
		{
			OperationId: "prepareAppRelease",
			Method:      http.MethodPut,
			Path:        "/v1/apps/{id}/prepare",
			Request: (*struct {
				ID string `path:"id" description:"application identifier."`
			})(nil),
			Description: "Downloads the containers and models an already installed release needs to run, without starting it.",
			Summary:     "Prepares an installed release app",
			Tags:        []Tag{ApplicationTag},
			CustomSuccessResponse: &CustomResponseDef{
				ContentType:   "text/event-stream",
				DataStructure: "",
				Description: `A stream of Server-Sent Events (SSE) that notifies the progress.
The client will receive events formatted as follows:

**Event 'progress'**:
Contains a JSON object with the percentage of completion.
'event: progress'
'data: {"name":"containers","progress":25}'
A model download also carries its bytes, named after the model.
'data: {"name":"yolox-object-detection","progress":60,"current":1048576,"total":4194304}'

**Event 'message'**:
Contains a JSON object with an informational message.
'event: message'
'data: {"message":"downloading..."}'

**Event 'done'**:
Contains a JSON object with the prepared app.
'event: done'
'data: {"id":"dXNlcjpteS1yZWxlYXNl","name":"my-release","release":"my-release-20270101","target":"unoq"}'

**Event 'error'**:
Contains a JSON object with the details of an error.
'event: error'
'data: {"code":"INTERNAL_SERVER_ERROR","message":"An error occurred during operation"}'

The error code is one of:
` + downloadErrorCodesDoc + `- 'bad_request': the app is not installed from a release.
- 'no_disk_space': the disk is full.
- 'INTERNAL_SERVER_ERROR': any other failure.
`,
			},
			PossibleErrors: []ErrorResponse{
				{StatusCode: http.StatusBadRequest, Reference: "#/components/responses/BadRequest"},
				{StatusCode: http.StatusPreconditionFailed, Reference: "#/components/responses/PreconditionFailed"},
				{StatusCode: http.StatusInternalServerError, Reference: "#/components/responses/InternalServerError"},
			},
		},
		{
			OperationId: "editApp",
			Method:      http.MethodPatch,
			Path:        "/v1/apps/{id}",
			Request:     httpapi.EditRequest{},
			Parameters: (*struct {
				ID string `path:"id" description:"application identifier."`
			})(nil),
			CustomSuccessResponse: &CustomResponseDef{
				ContentType:   "application/json",
				DataStructure: orchestrator.AppDetailedInfo{},
				Description:   "Successful response",
				StatusCode:    http.StatusOK,
			},
			Description: "Edit the given application. Is it possible to modify the default status, to add/remove/update bricks and bricks variables.",
			Summary:     "Update App Details",
			Tags:        []Tag{ApplicationTag},
			PossibleErrors: []ErrorResponse{
				{StatusCode: http.StatusPreconditionFailed, Reference: "#/components/responses/PreconditionFailed"},
				{StatusCode: http.StatusBadRequest, Reference: "#/components/responses/BadRequest"},
				{StatusCode: http.StatusConflict, Reference: "#/components/responses/Conflict"},
				{StatusCode: http.StatusInternalServerError, Reference: "#/components/responses/InternalServerError"},
			},
		},
		{
			OperationId: "getAppDetails",
			Method:      http.MethodGet,
			Path:        "/v1/apps/{id}",
			Request: (*struct {
				ID string `path:"id" description:"application identifier."`
			})(nil),
			CustomSuccessResponse: &CustomResponseDef{
				ContentType:   "application/json",
				DataStructure: orchestrator.AppDetailedInfo{},
				Description:   "Successful response",
				StatusCode:    http.StatusOK,
			},
			Description: "Return all the detail for the given app",
			Summary:     "Get app/example detail",
			Tags:        []Tag{ApplicationTag},
			PossibleErrors: []ErrorResponse{
				{StatusCode: http.StatusPreconditionFailed, Reference: "#/components/responses/PreconditionFailed"},
				{StatusCode: http.StatusInternalServerError, Reference: "#/components/responses/InternalServerError"},
			},
		},
		{
			OperationId: "getAppsEvents",
			Method:      http.MethodGet,
			Path:        "/v1/apps/events",
			CustomSuccessResponse: &CustomResponseDef{
				ContentType:   "text/event-stream",
				DataStructure: orchestrator.LogMessage{},
			},
			Description: `A stream of Server-Sent Events (SSE) that notifies the apps status.
The client will receive events formatted as follows:

**Event 'app'**:
Contains a JSON object with an informational message.
'event: app'
'data: {"id":"dXNlcjpleGFtcG","name":"example-app-for-status-events","description":"My app description","icon":"💻","status":"running","example":false,"default":false}'

**Event 'error'**:
Contains a JSON object with the details of an error.
'event: error'
'data: {"code":"INTERNAL_SERVER_ERROR","message":"An error occurred during operation"}'
`,
			Summary: "Get application events",
			Tags:    []Tag{ApplicationTag},
			PossibleErrors: []ErrorResponse{
				{StatusCode: http.StatusInternalServerError, Reference: "#/components/responses/InternalServerError"},
			},
		},
		{
			OperationId: "importApp",
			Method:      http.MethodPost,
			Path:        "/v1/apps/import",
			Parameters:  nil,
			Request: (*struct {
				File []byte `form:"file" description:"The ZIP archive. Must contain app.yaml (with a valid 'name') and python/main.py. The app folder name will be calculated from the app name." validate:"required"`
			})(nil),
			CustomSuccessResponse: &CustomResponseDef{
				ContentType: "application/json",
				StatusCode:  http.StatusCreated,
				DataStructure: struct {
					ID string `json:"id" description:"The Base64 encoded identifier of the imported application."`
				}{},
				Description: "Application imported successfully.",
			},
			Description: "Imports a new application from a ZIP file. The system extracts the archive, validates the app.yaml manifest, sanitizes the name, and returns the ID in Base64.",
			Summary:     "Imports an app from ZIP",
			Tags:        []Tag{ApplicationTag},
			PossibleErrors: []ErrorResponse{
				{StatusCode: http.StatusBadRequest, Reference: "#/components/responses/BadRequest"},
				{StatusCode: http.StatusConflict, Reference: "#/components/responses/Conflict"},
				{StatusCode: http.StatusInternalServerError, Reference: "#/components/responses/InternalServerError"},
			},
		},
		{
			OperationId: "exportApp",
			Method:      http.MethodGet,
			Path:        "/v1/apps/{id}/export",
			Request: (*struct {
				ID string `path:"id" description:"application identifier."`
			})(nil),
			Parameters: (*struct {
				IncludeData bool `query:"include_data" description:"If true, the exported archive will include the 'data' directory. Default is false."`
			})(nil),
			CustomSuccessResponse: &CustomResponseDef{
				ContentType:   "application/zip",
				DataStructure: []byte{},
				Description:   "The ZIP archive containing the application structure.",
				StatusCode:    http.StatusOK,
			},
			Description: "Exports the application folder structure as a ZIP file.",
			Summary:     "Exports an app as ZIP",
			Tags:        []Tag{ApplicationTag},
			PossibleErrors: []ErrorResponse{
				{StatusCode: http.StatusBadRequest, Reference: "#/components/responses/BadRequest"},
				{StatusCode: http.StatusNotFound, Reference: "#/components/responses/NotFound"},
				{StatusCode: http.StatusInternalServerError, Reference: "#/components/responses/InternalServerError"},
			},
		},
		{
			OperationId: "getAppEvents",
			Method:      http.MethodGet,
			Path:        "/v1/apps/{id}/events",
			Request: (*struct {
				ID string `path:"id" description:"application identifier."`
			})(nil),
			CustomSuccessResponse: &CustomResponseDef{
				ContentType:   "text/event-stream",
				DataStructure: orchestrator.LogMessage{},
			},
			Description: "Returns events for a specific app ",
			Summary:     "Get application events",
			Tags:        []Tag{ApplicationTag},
			PossibleErrors: []ErrorResponse{
				{StatusCode: http.StatusInternalServerError, Reference: "#/components/responses/InternalServerError"},
			},
		},
		{
			OperationId: "getAppLogs",
			Method:      http.MethodGet,
			Path:        "/v1/apps/{id}/logs",
			Request: (*struct {
				ID       string `path:"id" description:"application identifier."`
				Filter   string `query:"filter"`
				Tail     int    `query:"tail"`
				Nofollow bool   `query:"nofollow"`
			})(nil),
			CustomSuccessResponse: &CustomResponseDef{
				ContentType:   "text/event-stream",
				DataStructure: handlers.ResponseLogs{},
			},
			Description: "Obtain a ServerSentEvent stream of logs. It is possible to apply different filters.",
			Summary:     "Get the logs of a running app",
			Tags:        []Tag{ApplicationTag},
			PossibleErrors: []ErrorResponse{
				{StatusCode: http.StatusBadRequest, Reference: "#/components/responses/BadRequest"},
				{StatusCode: http.StatusPreconditionFailed, Reference: "#/components/responses/PreconditionFailed"},
				{StatusCode: http.StatusInternalServerError, Reference: "#/components/responses/InternalServerError"},
			},
		},
		{
			OperationId: "createApp",
			Method:      http.MethodPost,
			Path:        "/v1/apps",
			Request:     httpapi.CreateAppRequest{},
			Parameters: (*struct {
				SkipSketch bool `query:"skip-sketch" description:"If true, the app will not be created with the sketch part."`
			})(nil),
			CustomSuccessResponse: &CustomResponseDef{
				ContentType:   "application/json",
				DataStructure: orchestrator.CreateAppResponse{},
				Description:   "Successful response",
				StatusCode:    http.StatusCreated,
			},
			Description: "Creates a new app in the default app location.",
			Summary:     "Creates a new app",
			Tags:        []Tag{ApplicationTag},
			PossibleErrors: []ErrorResponse{
				{StatusCode: http.StatusBadRequest, Reference: "#/components/responses/BadRequest"},
				{StatusCode: http.StatusConflict, Reference: "#/components/responses/Conflict"},
				{StatusCode: http.StatusInternalServerError, Reference: "#/components/responses/InternalServerError"},
			},
		},
		{
			OperationId: "getApps",
			Method:      http.MethodGet,
			Path:        "/v1/apps",
			Request:     (*orchestrator.ListAppRequest)(nil),
			Parameters: (*struct {
				Filter string              `query:"filter" description:"Filters apps by apps,examples,releases,default"`
				Status orchestrator.Status `query:"status" description:"Filters applications by status"`
			})(nil),
			CustomSuccessResponse: &CustomResponseDef{
				ContentType:   "application/json",
				DataStructure: httpapi.AppListResponse{},
				Description:   "Successful response",
				StatusCode:    http.StatusOK,
			},
			Description: "Returns a list of all apps, and example present. It is also possible to apply different filters.",
			Summary:     "Get a list of installed apps/examples",
			Tags:        []Tag{ApplicationTag},
			PossibleErrors: []ErrorResponse{
				{StatusCode: http.StatusInternalServerError, Reference: "#/components/responses/InternalServerError"},
			},
		},
		{
			OperationId: "getBrickDetails",
			Method:      http.MethodGet,
			Path:        "/v1/bricks/{id}",
			Request: (*struct {
				ID string `path:"id" description:"brick identifier."`
			})(nil),
			CustomSuccessResponse: &CustomResponseDef{
				ContentType:   "application/json",
				DataStructure: bricks.BrickDetailsResult{},
				Description:   "Successful response",
				StatusCode:    http.StatusOK,
			},
			Description: "Returns a detailed list of property associated to the given brick.",
			Summary:     "Detail of a brick",
			Tags:        []Tag{BrickTag},
			PossibleErrors: []ErrorResponse{
				{StatusCode: http.StatusBadRequest, Reference: "#/components/responses/BadRequest"},
				{StatusCode: http.StatusNotFound, Reference: "#/components/responses/NotFound"},
				{StatusCode: http.StatusInternalServerError, Reference: "#/components/responses/InternalServerError"}},
		},
		{
			OperationId: "getBricks",
			Method:      http.MethodGet,
			Path:        "/v1/bricks",
			Request: (*struct {
				Query string `query:"query" description:"Return only the bricks that contain every word of the query, ignoring case."`
			})(nil),
			CustomSuccessResponse: &CustomResponseDef{
				ContentType:   "application/json",
				DataStructure: bricks.BrickListResult{},
				Description:   "Successful response",
				StatusCode:    http.StatusOK,
			},
			Description: "Returns the built-in bricks and the bricks of the bricks index, one entry per brick. The bricks of the index list their versions that support the board, from the newest, marking the installed ones.",
			Summary:     "Get a list of available bricks",
			Tags:        []Tag{BrickTag},
			PossibleErrors: []ErrorResponse{
				{StatusCode: http.StatusInternalServerError, Reference: "#/components/responses/InternalServerError"},
			},
		},
		{
			OperationId: "installBrick",
			Method:      http.MethodPut,
			Path:        "/v1/bricks/{id}",
			Parameters: (*struct {
				ID      string `path:"id" description:"The id of a third-party brick in the bricks index, in the form NAMESPACE:NAME." example:"acme:camera"`
				Version string `query:"version" description:"The version to install. Without it, the latest version is installed. It must support the board." example:"1.0.0"`
			})(nil),
			CustomSuccessResponse: &CustomResponseDef{
				ContentType:   "text/event-stream",
				DataStructure: "",
				Description: `A stream of Server-Sent Events (SSE) reporting the install.

**Event 'message'**:
A line of information: a warning when the bricks index cannot be updated and the saved one is
used, and the lines of the pull of the container images of the brick.
'event: message'
'data: {"message":"Pulling container image ghcr.io/acme/camera:1.0.0 ..."}'

**Event 'progress'**:
The progress of the download of the brick, named after the brick and its version, then of the
pull of its container images, named after the image being pulled.
'event: progress'
'data: {"name":"acme:camera@1.0.0","current":524288,"total":1048576,"progress":50}'
'data: {"name":"Pulling image 1/1 (ghcr.io/acme/camera)","current":75876627,"total":105454144,"progress":71.95}'

**Event 'done'**:
The installed brick and version. "already_installed" is true when the version was installed
already and nothing was done.
'event: done'
'data: {"id":"acme:camera","version":"1.0.0","already_installed":false}'

**Event 'error'**:
Contains a JSON object with the details of an error. The 200 status is sent with the stream, so
every later failure is an error event. A disk with no free space for the brick or its images has
the code 'insufficient_storage'.
'event: error'
'data: {"code":"INTERNAL_SERVER_ERROR","message":"An error occurred during operation"}'
'data: {"code":"insufficient_storage","message":"downloading brick acme:camera@1.0.0: not enough disk space to install the brick: 1048576 bytes needed, 524288 bytes free"}'
`,
			},
			Description: `Install a third-party brick from the bricks index, with the container images it needs. The progress is a stream of Server-Sent Events.

The bricks index is updated first when it is missing, broken or older than one hour. If the update fails, the saved index is used and the stream starts with a warning; without a saved index the request fails with 503.

A brick or version not in the index returns 404. A version that does not support the board returns 400. Without a version, the latest version is installed, and the request returns 400 if it does not support the board, even when an older version does.

The request is idempotent: a version already installed is not downloaded again, and the stream sends "done" immediately.`,
			Summary: "Install a third-party brick",
			Tags:    []Tag{BrickTag},
			// Only the failures that come before the stream opens. No 507: the disk space is
			// known later, so that failure is an event.
			PossibleErrors: []ErrorResponse{
				{StatusCode: http.StatusBadRequest, Reference: "#/components/responses/BadRequest"},
				{StatusCode: http.StatusNotFound, Reference: "#/components/responses/NotFound"},
				{StatusCode: http.StatusInternalServerError, Reference: "#/components/responses/InternalServerError"},
				{StatusCode: http.StatusServiceUnavailable, Reference: "#/components/responses/ServiceUnavailable"},
			},
		},
		{
			OperationId: "uninstallBrick",
			Method:      http.MethodDelete,
			Path:        "/v1/bricks/{id}",
			Parameters: (*struct {
				ID      string `path:"id" description:"The id of an installed third-party brick, in the form NAMESPACE:NAME." example:"acme:camera"`
				Version string `query:"version" description:"The version to uninstall. Without it, every installed version is uninstalled." example:"1.0.0"`
			})(nil),
			CustomSuccessResponse: &CustomResponseDef{
				ContentType:   "application/json",
				DataStructure: httpapi.BrickUninstallResponse{},
				Description:   "The brick is uninstalled",
				StatusCode:    http.StatusOK,
			},
			Description: `Uninstall a third-party brick, and remove the container images that only the uninstalled versions use.

A built-in brick returns 400. A brick, or a version, that is not installed returns 404.

A version used by a running app is not uninstalled, and the request returns 409. Without a version, one version in use blocks the whole uninstall: nothing is removed. Stop the app first, or uninstall the other versions one at a time.

A failure returns 500, and the versions field lists the versions removed before the failure: they are no longer on the board.`,
			Summary: "Uninstall a third-party brick",
			Tags:    []Tag{BrickTag},
			PossibleErrors: []ErrorResponse{
				{StatusCode: http.StatusBadRequest, Reference: "#/components/responses/BadRequest"},
				{StatusCode: http.StatusNotFound, Reference: "#/components/responses/NotFound"},
				{StatusCode: http.StatusConflict, Reference: "#/components/responses/Conflict"},
				{
					StatusCode:    http.StatusInternalServerError,
					DataStructure: httpapi.BrickUninstallErrorResponse{},
					Description:   "The uninstall failed, possibly after some versions were removed",
				},
			},
		},
		{
			OperationId: "getConfig",
			Method:      http.MethodGet,
			Path:        "/v1/config",
			Request:     nil,
			CustomSuccessResponse: &CustomResponseDef{
				ContentType:   "application/json",
				DataStructure: orchestrator.ConfigResponse{},
				Description:   "Successful response",
				StatusCode:    http.StatusOK,
			},
			Description: "returns information about current directory configuration used by the app",
			Summary:     "returns application configuration",
			Tags:        []Tag{ApplicationTag},
			PossibleErrors: []ErrorResponse{
				{StatusCode: http.StatusInternalServerError, Reference: "#/components/responses/InternalServerError"},
			},
		},
		{
			OperationId: "getExamples",
			Method:      http.MethodGet,
			Path:        "/v1/examples",
			Request:     nil,
			CustomSuccessResponse: &CustomResponseDef{
				ContentType:   "application/json",
				DataStructure: orchestrator.ExampleResponse{},
				Description:   "Successful response",
				StatusCode:    http.StatusOK,
			},
			Description: "returns the example structure for rendering",
			Summary:     "returns the example structure",
			Tags:        []Tag{ApplicationTag},
			PossibleErrors: []ErrorResponse{
				{StatusCode: http.StatusInternalServerError, Reference: "#/components/responses/InternalServerError"},
			},
		},
		{
			OperationId: "getVersions",
			Method:      http.MethodGet,
			Path:        "/v1/version",
			Request:     nil,
			CustomSuccessResponse: &CustomResponseDef{
				ContentType:   "application/json",
				DataStructure: handlers.VersionResponse{},
				Description:   "Successful response",
				StatusCode:    http.StatusOK,
			},
			Description: "returns the application current version",
			Summary:     "application version",
			Tags:        []Tag{ApplicationTag},
			PossibleErrors: []ErrorResponse{
				{StatusCode: http.StatusInternalServerError, Reference: "#/components/responses/InternalServerError"},
			},
		},
		{
			OperationId: "getAIModels",
			Method:      http.MethodGet,
			Path:        "/v1/models",
			Request: (*struct {
				Bricks string `query:"bricks" description:"Filter models by bricks. If not specified, all models are returned."`
			})(nil),
			CustomSuccessResponse: &CustomResponseDef{
				ContentType:   "application/json",
				DataStructure: models.AIModelsListResult{},
				Description:   "Successful response",
				StatusCode:    http.StatusOK,
			},
			Description: "Returns the list of AI models available in the system. It is possible to filter the models by bricks.",
			Summary:     "Get a list of available AI models",
			Tags:        []Tag{AIModelsTag},
			PossibleErrors: []ErrorResponse{
				{StatusCode: http.StatusInternalServerError, Reference: "#/components/responses/InternalServerError"},
			},
		},
		{
			OperationId: "deleteAIModel",
			Method:      http.MethodDelete,
			Path:        "/v1/models/{id}",
			Request: (*struct {
				ID    string `path:"id" description:"AI model identifier." example:"bGxhbWFjcHA6dW5zbG90aC9TbW9sTE0yLTEzNU0tSW5zdHJ1Y3QtR0dVRi9TbW9sTE0yLTEzNU0tSW5zdHJ1Y3QtUTRfS19N"`
				Force bool   `query:"force" description:"If true, deletes the model even if referenced by apps."`
			})(nil),
			CustomSuccessResponse: &CustomResponseDef{
				StatusCode:  http.StatusNoContent,
				Description: "AI model successfully deleted",
			},
			Description: "Deletes a specific AI model. By default, fails if referenced by apps unless force=true is provided.",
			Summary:     "Delete an AI model",
			Tags:        []Tag{AIModelsTag},
			PossibleErrors: []ErrorResponse{
				{StatusCode: http.StatusBadRequest, Reference: "#/components/responses/BadRequest"},
				{StatusCode: http.StatusNotFound, Reference: "#/components/responses/NotFound"},
				{StatusCode: http.StatusConflict, Reference: "#/components/responses/Conflict"},
				{StatusCode: http.StatusInternalServerError, Reference: "#/components/responses/InternalServerError"},
			},
		},
		{
			OperationId: "getAIModelDetails",
			Method:      http.MethodGet,
			Path:        "/v1/models/{id}",
			Request: (*struct {
				ID string `path:"id" description:"AI model identifier." example:"bGxhbWFjcHA6dW5zbG90aC9TbW9sTE0yLTEzNU0tSW5zdHJ1Y3QtR0dVRi9TbW9sTE0yLTEzNU0tSW5zdHJ1Y3QtUTRfS19N"`
			})(nil),
			CustomSuccessResponse: &CustomResponseDef{
				ContentType:   "application/json",
				DataStructure: models.AIModelItem{},
				Description:   "Successful response",
				StatusCode:    http.StatusOK,
			},
			Description: "Returns the details of a specific AI model.",
			Summary:     "Get AI model details",
			Tags:        []Tag{AIModelsTag},
			PossibleErrors: []ErrorResponse{
				{StatusCode: http.StatusBadRequest, Reference: "#/components/responses/BadRequest"},
				{StatusCode: http.StatusNotFound, Reference: "#/components/responses/NotFound"},
				{StatusCode: http.StatusInternalServerError, Reference: "#/components/responses/InternalServerError"},
			},
		},
		{
			OperationId: "installEIModel",
			Method:      http.MethodPut,
			Path:        "/v1/models/ei/projects/{projectID}",
			Request: (*struct {
				ProjectID int    `path:"projectID" description:"Edge Impulse project ID" example:"123456" required:"true"`
				ImpulseID int    `json:"impulse_id" description:"Edge Impulse impulse ID" example:"1" required:"true"`
				PrjApiKey string `header:"x-api-key" description:"Edge Impulse project API key" example:"your_edge_impulse_api_token" required:"true"`
			})(nil),
			CustomSuccessResponse: &CustomResponseDef{
				ContentType:   "application/json",
				DataStructure: models.AIModelItem{},
				Description:   "Successful response",
				StatusCode:    http.StatusOK,
			},
			Description: "Download and install a custom Edge Impulse AI model using the provided project API key.",
			Summary:     "Download and install a custom Edge Impulse AI model",
			Tags:        []Tag{AIModelsTag},
			PossibleErrors: []ErrorResponse{
				{StatusCode: http.StatusInternalServerError, Reference: "#/components/responses/InternalServerError"},
				{StatusCode: http.StatusUnauthorized, Reference: "#/components/responses/Unauthorized"},
				{StatusCode: http.StatusForbidden, Reference: "#/components/responses/Forbidden"},
				{StatusCode: http.StatusBadRequest, Reference: "#/components/responses/BadRequest"},
				{StatusCode: http.StatusInsufficientStorage, Reference: "#/components/responses/InsufficientStorage"},
			},
		},
		{
			OperationId: "installModel",
			Method:      http.MethodPut,
			Path:        "/v1/models/{id}",
			Parameters: (*struct {
				ModelID string `path:"id" description:"The id of a model in the internal model list." example:"bGxhbWFjcHA6Z2VtbWEtMy0xYi1pdC1RNF8w"`
			})(nil),
			CustomSuccessResponse: &CustomResponseDef{
				ContentType:   "text/event-stream",
				DataStructure: "",
				Description: `A stream of Server-Sent Events (SSE) reporting the download.

**Event 'message'**:
A line of progress information from the handler.
'event: message'
'data: {"message":"Downloading to: /models/llamacpp/unsloth/SmolLM2-135M-Instruct-GGUF"}'

**Event 'progress'**:
The bytes transferred for the file in download. "name" is the file name, not the model id. A
vision model reports the model file and the projection file under their own names.
'event: progress'
'data: {"name":"SmolLM2-135M-Instruct-Q4_K_M.gguf","current":75876627,"total":105454144,"progress":71.95}'

**Event 'done'**:
The installed model, with the values from its entry in the internal model list.
'event: done'
'data: {"id":"bGxhbWFjcHA6dW5zbG90aC9TbW9sTE0yLTEzNU0tSW5zdHJ1Y3QtR0dVRi9TbW9sTE0yLTEzNU0tSW5zdHJ1Y3QtUTRfS19N","id_decoded":"llamacpp:unsloth/SmolLM2-135M-Instruct-GGUF/SmolLM2-135M-Instruct-Q4_K_M","name":"unsloth/SmolLM2-135M-Instruct-GGUF/SmolLM2-135M-Instruct-Q4_K_M","status":"installed"}'

**Event 'error'**:
Contains a JSON object with the details of an error. The 200 status is sent with the stream, so
every later failure is an error event. A models directory with no free space has the code
'insufficient_storage'.
'event: error'
'data: {"code":"INTERNAL_SERVER_ERROR","message":"An error occurred during operation"}'
'data: {"code":"insufficient_storage","message":"insufficient storage to install model: model needs 34820885376 bytes, 3690143744 bytes free"}'
`,
			},
			Description: `Install an AI model from the internal model list. The progress is a stream of Server-Sent Events.

The path takes a model ID from the internal model list. An invalid model ID returns 404.

The request is idempotent: the handler does not transfer a model that is on disk again. A declaration with no handler installs the model itself, and the stream sends "done" immediately.`,
			Summary: "Install an AI model from the internal model list",
			Tags:    []Tag{AIModelsTag},
			// Only the failures that come before the stream opens. No 507: the handler
			// knows the disk space later, so that failure is an event.
			PossibleErrors: []ErrorResponse{
				{StatusCode: http.StatusBadRequest, Reference: "#/components/responses/BadRequest"},
				{StatusCode: http.StatusNotFound, Reference: "#/components/responses/NotFound"},
				{StatusCode: http.StatusInternalServerError, Reference: "#/components/responses/InternalServerError"},
			},
		},
		{
			OperationId: "downloadModel",
			Method:      http.MethodPost,
			Path:        "/v1/models",
			Request:     (*handlers.DownloadModelRequest)(nil),
			CustomSuccessResponse: &CustomResponseDef{
				ContentType:   "text/event-stream",
				DataStructure: "",
				Description: `A stream of Server-Sent Events (SSE) reporting the download.

**Event 'message'**:
A line of progress information from the handler.
'event: message'
'data: {"message":"Downloading to: /models/llamacpp/unsloth/SmolLM2-135M-Instruct-GGUF"}'

**Event 'progress'**:
The bytes transferred for the file in download. "name" is the file name, not the model id. A
vision model reports the model file and the projection file under their own names.
'event: progress'
'data: {"name":"SmolLM2-135M-Instruct-Q4_K_M.gguf","current":75876627,"total":105454144,"progress":71.95}'

**Event 'done'**:
The installed model. A declared model has the values from its own entry. For a download, the
downloader makes the id from the file that arrives, and adds the repository name. The caller
does not know that id before this event.
'event: done'
'data: {"id":"bGxhbWFjcHA6dW5zbG90aC9TbW9sTE0yLTEzNU0tSW5zdHJ1Y3QtR0dVRi9TbW9sTE0yLTEzNU0tSW5zdHJ1Y3QtUTRfS19N","id_decoded":"llamacpp:unsloth/SmolLM2-135M-Instruct-GGUF/SmolLM2-135M-Instruct-Q4_K_M","name":"unsloth/SmolLM2-135M-Instruct-GGUF/SmolLM2-135M-Instruct-Q4_K_M","status":"installed"}'

**Event 'error'**:
Contains a JSON object with the details of an error. The 200 status is sent with the stream, so
every later failure is an error event.
'event: error'
'data: {"code":"model_not_found","message":"Hugging Face model repository unsloth/nope does not exist, or is not public."}'
'data: {"code":"insufficient_storage","message":"insufficient storage to install model: model needs 34820885376 bytes, 3690143744 bytes free"}'
`,
			},
			Description: `Download an LLamaCPP AI model from a Hugging Face link. The progress is a stream of Server-Sent Events.

"model_url" is the URL of the model file on Hugging Face. It selects one file at one commit. For a vision model, "mmproj_url" is the URL of the projection file. Only llama.cpp models are supported: the file must be a GGUF file, and it goes in the llamacpp models directory.

The downloader makes the id from the file that it writes, and reports it in the "done" event. If the internal model list declares that file, the answer is the declared model.

Hugging Face reads the URL at the download only, so a bad URL is an error event. The request is idempotent: the handler does not transfer a file that is on disk again.
`,
			Summary: "Download a LLamaCPP model from Hugging Face",
			Tags:    []Tag{AIModelsTag},
			PossibleErrors: []ErrorResponse{
				{StatusCode: http.StatusBadRequest, Reference: "#/components/responses/BadRequest"},
				{StatusCode: http.StatusInternalServerError, Reference: "#/components/responses/InternalServerError"},
			},
		},
		{
			OperationId: "getSystemResources",
			Method:      http.MethodGet,
			Path:        "/v1/system/resources",
			CustomSuccessResponse: &CustomResponseDef{
				ContentType:   "text/event-stream",
				DataStructure: "",
				Description: `A stream of Server-Sent Events (SSE) that notifies the stats.
The client will receive events formatted as follows:

**Event 'cpu'**:
Contains a JSON object with the CPU information.
'event: stats'
'data: {"used_percent": 0.25}'

**Event 'mem'**:
Contains a JSON object with the memory information.
'event: mem'
'data: {"used": 1024, "total": 2048}'

**Event 'disk'**:
Contains a JSON object with the disk information.
'event: disk'
'data: {"path":"/", "used": 512, "total": 1024}'

**Event 'error'**:
Contains a JSON object with the details of an error.
'event: error'
'data: {"code":"INTERNAL_SERVER_ERROR","message":"An error occurred during operation"}'
`,
			},
			Description: "Returns the system resources usage, such as memory, disk and CPU.",
			Summary:     "Get system resources usage",
			Tags:        []Tag{SystemTag},
			PossibleErrors: []ErrorResponse{
				{StatusCode: http.StatusInternalServerError, Reference: "#/components/responses/InternalServerError"},
			},
		},
		{
			OperationId: "checkUpdate",
			Method:      http.MethodGet,
			Path:        "/v1/system/update/check",
			Parameters: (*struct {
				OnlyArduino bool `query:"only-arduino" description:"If true, check only for Arduino packages that require an upgrade. Default is false."`
			})(nil),
			CustomSuccessResponse: &CustomResponseDef{
				ContentType:   "application/json",
				DataStructure: handlers.UpdateCheckResult{},
				Description:   "Successful response",
				StatusCode:    http.StatusOK,
			},
			Description: "Returns the details of packages to be upgraded.",
			Summary:     "Get the packages that requires an upgrade",
			Tags:        []Tag{SystemTag},
			PossibleErrors: []ErrorResponse{
				{StatusCode: http.StatusInternalServerError, Reference: "#/components/responses/InternalServerError"},
				{StatusCode: http.StatusBadRequest, Reference: "#/components/responses/BadRequest"},
				{StatusCode: http.StatusNoContent, Reference: "#/components/responses/NoContent"},
			},
		},
		{
			OperationId: "applyUpdate",
			Method:      http.MethodPut,
			Path:        "/v1/system/update/apply",
			Parameters: (*struct {
				OnlyArduino bool `query:"only-arduino" description:"If true, upgrade only the Arduino packages that require an upgrade. Default is false."`
			})(nil),
			CustomSuccessResponse: &CustomResponseDef{
				Description: "Successful response",
				StatusCode:  http.StatusOK,
			},
			Description: "Start the upgrade process.",
			Summary:     "Start the upgrade process in background",
			Tags:        []Tag{SystemTag},
			PossibleErrors: []ErrorResponse{
				{StatusCode: http.StatusConflict, Reference: "#/components/responses/Conflict"},
				{StatusCode: http.StatusNoContent, Reference: "#/components/responses/NoContent"},
				{StatusCode: http.StatusInternalServerError, Reference: "#/components/responses/InternalServerError"},
			},
		},
		{
			OperationId: "eventsUpdate",
			Method:      http.MethodGet,
			Path:        "/v1/system/update/events",
			Request:     nil,
			Description: "Returns the events of current update process.",
			Summary:     "SSE stream of the update process",
			Tags:        []Tag{SystemTag},
			CustomSuccessResponse: &CustomResponseDef{
				ContentType:   "text/event-stream",
				DataStructure: "",
				Description: `A stream of Server-Sent Events (SSE) that notifies the progress of the update process.
The 'done' and 'restarting' events are the only terminal event: an 'error' reports a step that failed but does
not end the operation, so the client should collect the errors received during the stream and
present a final summary once 'done' arrives.
The client will receive events formatted as follows:

**Event 'log'**:
Contains a log message of the apt upgrade command.
'event: log'
'data: "updating package: 0.25"'

**Event 'starting'**:
Contains a string with the message that a step of the upgrade process is starting.
'event: starting'
'data: Upgrade is starting'

**Event 'progress'**:
Contains a JSON object with the overall completion percentage of the update process,
from 0 to 100, and the step it is currently executing.
'event: progress'
'data: {"step":"docker images download","progress":44}'

**Event 'restarting'**:
Contains a string with the message that the upgrade is completed and the system is restarting.
'event: restarting'
'data: Upgrade completed. Restarting'

**Event 'error'**:
Contains a JSON object with the details of a step that failed. It does not end the operation:
the upgrade continues and 'done' is emitted anyway.
'event: error'
'data: {"code":"internal_service_err","message":"An error occurred during operation"}'

**Event 'done'**:
Contains a string with the message that the update process is complete. It is emitted last,
also when 'error' events were received.
'event: done'
'data: Update completed'
`,
			},
			PossibleErrors: []ErrorResponse{
				{StatusCode: http.StatusInternalServerError, Reference: "#/components/responses/InternalServerError"},
			},
		},
		{
			OperationId: "getAppBrickInstances",
			Method:      http.MethodGet,
			Path:        "/v1/apps/{appID}/bricks",
			Parameters: (*struct {
				ID string `path:"appID" description:"application identifier."`
			})(nil),
			CustomSuccessResponse: &CustomResponseDef{
				ContentType:   "application/json",
				DataStructure: bricks.AppBrickInstancesResult{},
				Description:   "Successful response",
				StatusCode:    http.StatusOK,
			},
			Description: "Get the list of brick instances for a specific app.",
			Summary:     "Get brick instances for an app",
			Tags:        []Tag{ApplicationTag},
			PossibleErrors: []ErrorResponse{
				{StatusCode: http.StatusPreconditionFailed, Reference: "#/components/responses/PreconditionFailed"},
				{StatusCode: http.StatusInternalServerError, Reference: "#/components/responses/InternalServerError"},
			},
		},
		{
			OperationId: "createAppLocalBrick",
			Method:      http.MethodPost,
			Path:        "/v1/apps/{appID}/bricks",
			Parameters: (*struct {
				ID string `path:"appID" description:"application identifier."`
			})(nil),
			Request: httpapi.AppLocalBrickCreateRequest{},
			CustomSuccessResponse: &CustomResponseDef{
				ContentType:   "application/json",
				DataStructure: httpapi.AppLocalBrickCreateResponse{},
				Description:   "Successful response",
				StatusCode:    http.StatusCreated,
			},
			Description: "Create a new local brick for an app.",
			Summary:     "Create a new local brick for an app",
			Tags:        []Tag{ApplicationTag},
			PossibleErrors: []ErrorResponse{
				{StatusCode: http.StatusBadRequest, Reference: "#/components/responses/BadRequest"},
				{StatusCode: http.StatusConflict, Reference: "#/components/responses/Conflict"},
				{StatusCode: http.StatusPreconditionFailed, Reference: "#/components/responses/PreconditionFailed"},
				{StatusCode: http.StatusInternalServerError, Reference: "#/components/responses/InternalServerError"},
			},
		},
		{
			OperationId: "getAppBrickInstanceByBrickID",
			Method:      http.MethodGet,
			Path:        "/v1/apps/{appID}/bricks/{brickID}",
			Parameters: (*struct {
				ID      string `path:"appID" description:"application identifier."`
				BrickID string `path:"brickID" description:"brick identifier."`
			})(nil),
			CustomSuccessResponse: &CustomResponseDef{
				ContentType:   "application/json",
				DataStructure: bricks.AppBrickInstanceDetails{},
				Description:   "Successful response",
				StatusCode:    http.StatusOK,
			},
			Description: "Get a specific brick instance for an app by its ID.",
			Summary:     "Get a specific brick instance by ID",
			Tags:        []Tag{ApplicationTag},
			PossibleErrors: []ErrorResponse{
				{StatusCode: http.StatusPreconditionFailed, Reference: "#/components/responses/PreconditionFailed"},
				{StatusCode: http.StatusBadRequest, Reference: "#/components/responses/BadRequest"},
				{StatusCode: http.StatusInternalServerError, Reference: "#/components/responses/InternalServerError"},
			},
		},
		{
			OperationId: "upsertAppBrickInstance",
			Method:      http.MethodPut,
			Path:        "/v1/apps/{appID}/bricks/{brickID}",
			Parameters: (*struct {
				ID      string `path:"appID" description:"application identifier."`
				BrickID string `path:"brickID" description:"brick identifier."`
			})(nil),
			Request: bricks.BrickCreateUpdateRequest{},
			CustomSuccessResponse: &CustomResponseDef{
				Description: "Successful response",
				StatusCode:  http.StatusOK,
			},
			Description: "Upsert a brick instance for an app. If the instance does not exist, it will be created. If it exists, it will be updated. " +
				"A third-party brick can be pinned to a version. If it is not installed in that version, or in any version when it is not pinned, " +
				"it is added without being looked up in the bricks index, and the start of the app installs it: " +
				"until then, its variables and model cannot be set.",
			Summary: "Upsert a brick instance for an app",
			Tags:    []Tag{ApplicationTag},
			PossibleErrors: []ErrorResponse{
				{StatusCode: http.StatusPreconditionFailed, Reference: "#/components/responses/PreconditionFailed"},
				{StatusCode: http.StatusBadRequest, Reference: "#/components/responses/BadRequest"},
				{StatusCode: http.StatusInternalServerError, Reference: "#/components/responses/InternalServerError"},
			},
		},
		{
			OperationId: "updateAppBrickInstance",
			Method:      http.MethodPatch,
			Path:        "/v1/apps/{appID}/bricks/{brickID}",
			Parameters: (*struct {
				ID      string `path:"appID" description:"application identifier."`
				BrickID string `path:"brickID" description:"brick identifier."`
			})(nil),
			Request: bricks.BrickCreateUpdateRequest{},
			CustomSuccessResponse: &CustomResponseDef{
				Description: "Successful response",
				StatusCode:  http.StatusOK,
			},
			Description: "Update a brick instance for an app. It update/add only the provided fields. The version of the brick cannot be updated.",
			Summary:     "Update a brick instance for an app",
			Tags:        []Tag{ApplicationTag},
			PossibleErrors: []ErrorResponse{
				{StatusCode: http.StatusPreconditionFailed, Reference: "#/components/responses/PreconditionFailed"},
				{StatusCode: http.StatusBadRequest, Reference: "#/components/responses/BadRequest"},
				{StatusCode: http.StatusInternalServerError, Reference: "#/components/responses/InternalServerError"},
			},
		},
		{
			OperationId: "deleteAppBrickInstance",
			Method:      http.MethodDelete,
			Path:        "/v1/apps/{appID}/bricks/{brickID}",
			Parameters: (*struct {
				ID      string `path:"appID" description:"application identifier."`
				BrickID string `path:"brickID" description:"brick identifier."`
			})(nil),
			CustomSuccessResponse: &CustomResponseDef{
				Description: "Successful response",
				StatusCode:  http.StatusOK,
			},
			Description: "Delete a brick instance for an app. It will remove the brick instance from the app.",
			Summary:     "Delete a brick instance for an app",
			Tags:        []Tag{ApplicationTag},
			PossibleErrors: []ErrorResponse{
				{StatusCode: http.StatusPreconditionFailed, Reference: "#/components/responses/PreconditionFailed"},
				{StatusCode: http.StatusBadRequest, Reference: "#/components/responses/BadRequest"},
				{StatusCode: http.StatusInternalServerError, Reference: "#/components/responses/InternalServerError"},
			},
		},
		{
			OperationId: "renameAppLocalBrick",
			Method:      http.MethodPost,
			Path:        "/v1/apps/{appID}/bricks/{brickID}/rename",
			Parameters: (*struct {
				ID      string `path:"appID" description:"application identifier."`
				BrickID string `path:"brickID" description:"brick identifier."`
			})(nil),
			Request: httpapi.AppLocalBrickRenameRequest{},
			CustomSuccessResponse: &CustomResponseDef{
				ContentType:   "application/json",
				DataStructure: bricks.LocalBrickRenameResult{},
				Description:   "Successful response",
				StatusCode:    http.StatusOK,
			},
			Description: "Rename a local brick. Changes the brick's ID and folder name derived from the new name. Only local bricks can be renamed.",
			Summary:     "Rename a local brick",
			Tags:        []Tag{ApplicationTag},
			PossibleErrors: []ErrorResponse{
				{StatusCode: http.StatusBadRequest, Reference: "#/components/responses/BadRequest"},
				{StatusCode: http.StatusNotFound, Reference: "#/components/responses/NotFound"},
				{StatusCode: http.StatusConflict, Reference: "#/components/responses/Conflict"},
				{StatusCode: http.StatusPreconditionFailed, Reference: "#/components/responses/PreconditionFailed"},
				{StatusCode: http.StatusInternalServerError, Reference: "#/components/responses/InternalServerError"},
			},
		},
		{
			OperationId: "listLibraries",
			Method:      http.MethodGet,
			Path:        "/v1/libraries",
			Parameters: (*struct {
				Search       string `query:"search" description:"Search term to filter libraries by name, sentence, paragraph."`
				Architecture string `query:"architecture" description:"Filter libraries by target architecture"`
				Platform     string `query:"platform" description:"Filter libraries by platform"`
				Sort         string `query:"sort" description:"Sort order for the results" enum:"stars_asc,stars_desc,forks_asc,forks_desc,recent_asc,recent_desc" default:"stars_desc"`
				Page         int    `query:"page" description:"Page number for pagination" minimum:"1" default:"1"`
				Limit        int    `query:"limit" description:"Number of results per page" minimum:"1" maximum:"1000" default:"20"`
			})(nil),
			CustomSuccessResponse: &CustomResponseDef{
				ContentType:   "application/json",
				DataStructure: handlers.LibraryListResponse{},
				Description:   "Successful response with library search results",
				StatusCode:    http.StatusOK,
			},
			Description: "Search for Arduino libraries in the registry with various filters.",
			Summary:     "Search Arduino libraries",
			Tags:        []Tag{LibrariesTag},
			PossibleErrors: []ErrorResponse{
				{StatusCode: http.StatusBadRequest, Reference: "#/components/responses/BadRequest"},
				{StatusCode: http.StatusInternalServerError, Reference: "#/components/responses/InternalServerError"},
			},
		},
		{
			OperationId: "appSketchAddLibrary",
			Method:      http.MethodPut,
			Path:        "/v1/apps/{appID}/sketch/libraries/{libRef}",
			Parameters: (*struct {
				ID              string `path:"appID" description:"application identifier."`
				LibRef          string `path:"libRef" description:"library reference (\"LibraryName\" or \"LibraryName@Version\")."`
				AddDependencies bool   `query:"add_deps" description:"if set to \"true\", the library's dependencies will be added as well."`
			})(nil),
			CustomSuccessResponse: &CustomResponseDef{
				ContentType:   "application/json",
				DataStructure: handlers.SketchAddLibraryResponse{},
				Description:   "Successful response",
				StatusCode:    http.StatusOK,
			},
			Description: "Adds a library to the App' sketch. The library will be added to the sketch project file. The dependencies of the library may be optionally added as well.",
			Summary:     "Adds a library to the App' sketch.",
			Tags:        []Tag{ApplicationTag},
			PossibleErrors: []ErrorResponse{
				{StatusCode: http.StatusPreconditionFailed, Reference: "#/components/responses/PreconditionFailed"},
				{StatusCode: http.StatusBadRequest, Reference: "#/components/responses/BadRequest"},
				{StatusCode: http.StatusInternalServerError, Reference: "#/components/responses/InternalServerError"},
			},
		},
		{
			OperationId: "appSketchRemoveLibrary",
			Method:      http.MethodDelete,
			Path:        "/v1/apps/{appID}/sketch/libraries/{libRef}",
			Parameters: (*struct {
				ID                 string `path:"appID" description:"application identifier."`
				LibRef             string `path:"libRef" description:"library reference (\"LibraryName\" or \"LibraryName@Version\")."`
				RemoveDependencies bool   `query:"remove_deps" description:"if set to \"true\", the library's dependencies will be removed as well if not needed anymore."`
			})(nil),
			CustomSuccessResponse: &CustomResponseDef{
				ContentType:   "application/json",
				DataStructure: handlers.SketchRemoveLibraryResponse{},
				Description:   "Successful response",
				StatusCode:    http.StatusOK,
			},
			Description: "Removes a library from the App' sketch. The library will be removed from the sketch project file.",
			Summary:     "Removes a library from the App' sketch.",
			Tags:        []Tag{ApplicationTag},
			PossibleErrors: []ErrorResponse{
				{StatusCode: http.StatusPreconditionFailed, Reference: "#/components/responses/PreconditionFailed"},
				{StatusCode: http.StatusBadRequest, Reference: "#/components/responses/BadRequest"},
				{StatusCode: http.StatusInternalServerError, Reference: "#/components/responses/InternalServerError"},
			},
		},
		{
			OperationId: "appSketchListLibraries",
			Method:      http.MethodGet,
			Path:        "/v1/apps/{appID}/sketch/libraries",
			Parameters: (*struct {
				ID string `path:"appID" description:"application identifier."`
			})(nil),
			CustomSuccessResponse: &CustomResponseDef{
				ContentType:   "application/json",
				DataStructure: handlers.SketchListLibraryResponse{},
				Description:   "Successful response",
				StatusCode:    http.StatusOK,
			},
			Description: "Lists the libraries used in the App' sketch.",
			Summary:     "Lists the libraries used in the App' sketch.",
			Tags:        []Tag{ApplicationTag},
			PossibleErrors: []ErrorResponse{
				{StatusCode: http.StatusPreconditionFailed, Reference: "#/components/responses/PreconditionFailed"},
				{StatusCode: http.StatusBadRequest, Reference: "#/components/responses/BadRequest"},
				{StatusCode: http.StatusInternalServerError, Reference: "#/components/responses/InternalServerError"},
			},
		},
	}

	for _, op := range operations {
		if err := g.AddOperation(op); err != nil {
			slog.Error(
				"failed to register OpenApi operation",
				"path", op.Path,
				"method", op.Method,
				"error", err,
			)
		}
	}

	g.reflector.Spec.WithTags(
		f.Map(validTags, func(t Tag) openapi3.Tag {
			return openapi3.Tag{Name: string(t)}
		})...,
	)
}
func (g *Generator) AddOperation(config OperationConfig) error {
	opCtx, err := g.reflector.NewOperationContext(config.Method, config.Path)
	if err != nil {
		return err
	}
	opCtx.SetDescription(config.Description)
	opCtx.SetTags(f.Map(config.Tags, func(t Tag) string { return string(t) })...)
	opCtx.SetSummary(config.Summary)
	opCtx.AddReqStructure(config.Request)
	opCtx.SetID(config.OperationId)

	if config.Parameters != nil {
		opCtx.AddReqStructure(config.Parameters)
	}

	opCtx.AddRespStructure(config.CustomSuccessResponse.DataStructure, func(cu *openapi.ContentUnit) {
		cu.HTTPStatus = config.CustomSuccessResponse.StatusCode
		cu.ContentType = config.CustomSuccessResponse.ContentType
		cu.Description = config.CustomSuccessResponse.Description

		if cu.ContentType == "application/zip" {
			cu.Customize = func(cor openapi.ContentOrReference) {
				respOrRef, ok := cor.(*openapi3.ResponseOrRef)
				if !ok || respOrRef.Response == nil {
					return
				}
				content, exists := respOrRef.Response.Content[cu.ContentType]
				if !exists {
					return
				}
				if content.Schema != nil && content.Schema.Schema != nil {
					content.Schema.Schema.Type = new(openapi3.SchemaTypeString)
					content.Schema.Schema.Format = new("binary")
				}
			}
		}
	})
	for _, e := range config.PossibleErrors {
		if e.DataStructure != nil {
			opCtx.AddRespStructure(e.DataStructure, func(cu *openapi.ContentUnit) {
				cu.HTTPStatus = e.StatusCode
				cu.Description = e.Description
			})
			continue
		}
		opCtx.AddRespStructure(e, func(cu *openapi.ContentUnit) {
			cu.Customize = func(cor openapi.ContentOrReference) {
				cor.SetReference(e.Reference)
			}
			cu.HTTPStatus = e.StatusCode
		})
	}

	err = g.reflector.AddOperation(opCtx)
	if err != nil {
		return err
	}
	return nil
}
