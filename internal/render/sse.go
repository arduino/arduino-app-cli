// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package render

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sync/atomic"
	"time"
)

type SSEErrCode string

const (
	InternalServiceErr  SSEErrCode = "INTERNAL_SERVER_ERROR"
	BadRequestErr       SSEErrCode = "bad_request"
	AppAlreadyExistsErr SSEErrCode = "app_already_exists"
	NotPreparedErr      SSEErrCode = "not_prepared"

	GenericErr                           SSEErrCode = "generic_error"
	NoDiskSpaceErr                       SSEErrCode = "no_disk_space"
	AppArchiveRejectedErr                SSEErrCode = "app_archive_rejected"
	AppYamlInvalidErr                    SSEErrCode = "app_yaml_invalid"
	AppNotCompatibleErr                  SSEErrCode = "app_not_compatible"
	ExtractionErr                        SSEErrCode = "extraction_error"
	AdditionalResourceDownloadErr        SSEErrCode = "additional_resource_download_error"
	AdditionalResourceDownloadNoSpaceErr SSEErrCode = "additional_resource_download_error_no_disk_space"
	AnotherAppRunningErr                 SSEErrCode = "another_app_running"
)

type SSEErrorData struct {
	Code    SSEErrCode `json:"code"`
	Message string     `json:"message,omitempty"`
}

// SSEEventType is the name of an event, the one the client dispatches it by.
type SSEEventType string

const (
	ProgressEvent SSEEventType = "progress"
	MessageEvent  SSEEventType = "message"
	DoneEvent     SSEEventType = "done"
	ErrorEvent    SSEEventType = "error"
	CloseEvent    SSEEventType = "close"
)

type SSEEvent struct {
	Type SSEEventType `json:"type"`
	Data any          `json:"data"`
}

func NewErrorEvent(data any) SSEEvent {
	return SSEEvent{
		Type: ErrorEvent,
		Data: data,
	}
}

type sseFlusher interface {
	http.Flusher
	io.Writer
}

// SSELog is the data of a MessageEvent: a line of output.
type SSELog struct {
	Message string `json:"message"`
}

// SSEProgress is the data of a ProgressEvent: Current of Total bytes of Name.
type SSEProgress struct {
	Name     string  `json:"name"`
	Total    int64   `json:"total"`
	Current  int64   `json:"current"`
	Progress float32 `json:"progress"`
}

// SSESender is the part of an SSEStream that sends events. An interface so a test can record the
// events without an http.ResponseWriter and the stream's goroutine.
type SSESender interface {
	Send(event SSEEvent)
	SendError(event SSEErrorData)
}

type SSEStream struct {
	sseFlusher sseFlusher

	heartbeatInterval time.Duration
	messageCh         chan SSEEvent
	isClosing         atomic.Bool

	shutdownFn context.CancelFunc
	stoppedCh  chan struct{}
	ctx        context.Context
}

func NewSSEStream(ctx context.Context, w http.ResponseWriter) (*SSEStream, error) {
	// set the write deadline to avoid the connection to be closed by the server. A writer of no
	// net/http server, such as one of an in-process or wasm host, has no deadline to set.
	if dw, ok := w.(interface{ SetWriteDeadline(time.Time) error }); ok {
		if err := dw.SetWriteDeadline(time.Time{}); err != nil {
			return nil, fmt.Errorf("failed to set write deadline: %w", err)
		}
	}

	flusher, ok := w.(sseFlusher)
	if !ok {
		return nil, fmt.Errorf("failed to cast http.ResponseWriter to http.Flusher")
	}

	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")

	const maxStreamTime = 24 * time.Hour

	// The write loop outlives the request context on purpose: it lets the handler
	// flush its last events when a shutdown cancels the request. Close ends it.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), maxStreamTime)
	s := &SSEStream{
		sseFlusher:        flusher,
		heartbeatInterval: 30 * time.Second,
		messageCh:         make(chan SSEEvent),
		isClosing:         atomic.Bool{},
		shutdownFn:        cancel,
		stoppedCh:         make(chan struct{}),
		ctx:               ctx,
	}

	go s.loop()

	return s, nil
}

func (s *SSEStream) loop() {
	defer func() {
		// This is kept for backward compatibility. We should remove this in the future.
		_ = s.send(SSEEvent{Type: ErrorEvent, Data: SSEErrorData{Code: "SERVER_CLOSED"}})

		// Notify the client that the stream is closed
		_ = s.send(SSEEvent{Type: CloseEvent, Data: "Stream closed by server"})
		close(s.stoppedCh)
	}()

	for {
		select {
		case <-s.ctx.Done():
			slog.Debug("SSE stream closed")
			return
		case <-time.After(s.heartbeatInterval):
			if err := s.heartbeat(); err != nil {
				slog.Error("failed to send ping", slog.Any("error", err))
				return
			}
		case event, canProduce := <-s.messageCh:
			if !canProduce {
				slog.Debug("events channel is closed")
				return
			}
			if err := s.send(event); err != nil {
				slog.Debug("failed to send SSE event", slog.String("event", string(event.Type)), slog.Any("error", err))
				return
			}
		}
	}
}

func (s *SSEStream) Send(event SSEEvent) {
	if s.isClosing.Load() {
		slog.Debug("SSE stream is closing, ignoring event", slog.String("event", string(event.Type)))
		return
	}
	select {
	case s.messageCh <- event:
	case <-s.stoppedCh:
		// The write loop is gone, a failed write above all: never block the caller.
		slog.Debug("SSE stream is stopped, ignoring event", slog.String("event", string(event.Type)))
	}
}

func (s *SSEStream) SendError(event SSEErrorData) {
	s.Send(SSEEvent{Type: ErrorEvent, Data: event})
}

func (s *SSEStream) Close() {
	if !s.isClosing.CompareAndSwap(false, true) {
		// already closed
		return
	}
	s.shutdownFn()
	<-s.stoppedCh
}

func (s *SSEStream) send(e SSEEvent) error {
	if e.Type != "" {
		if _, err := s.sseFlusher.Write([]byte("event: " + string(e.Type) + "\n")); err != nil {
			return err
		}
	}
	if _, err := s.sseFlusher.Write([]byte("data: ")); err != nil {
		return err
	}
	if err := json.NewEncoder(s.sseFlusher).Encode(e.Data); err != nil {
		return err
	}

	// Json add a default \n at the end of the json, so we need to add another one
	if _, err := s.sseFlusher.Write([]byte("\n")); err != nil {
		return err
	}

	s.sseFlusher.Flush()
	return nil
}

func (s *SSEStream) heartbeat() error {
	if s.isClosing.Load() {
		slog.Debug("SSE stream is closing, ignoring event", slog.String("event", "error"))
		return nil
	}
	if _, err := s.sseFlusher.Write([]byte("event: heartbeat\n\n")); err != nil {
		return fmt.Errorf("failed to send heartbeat: %w", err)
	}
	s.sseFlusher.Flush()
	return nil
}
