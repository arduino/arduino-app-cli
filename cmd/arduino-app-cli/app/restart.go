// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package app

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/arduino/arduino-app-cli/cmd/arduino-app-cli/completion"
	"github.com/arduino/arduino-app-cli/cmd/arduino-app-cli/internal/servicelocator"
	"github.com/arduino/arduino-app-cli/cmd/feedback"
	"github.com/arduino/arduino-app-cli/internal/orchestrator"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/app"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/config"
)

func newRestartCmd(cfg config.Configuration) *cobra.Command {
	var verbose, force bool
	cmd := &cobra.Command{
		Use:   "restart app_path",
		Short: "Restart or Start an Arduino App, doing a quick \"reload\" if possible",
		Long: "Restart an Arduino App in a way equivalent to doing a stop and a start.\n" +
			"If the changes since the app start are minor enough, the app will be reloaded (which is quicker).\n" +
			"App releases are always stopped and started.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				return cmd.Help()
			}
			appToStart, err := Load(args[0])
			if err != nil {
				feedback.Fatal(err.Error(), feedback.ErrBadArgument)
			}
			return restartHandler(cmd.Context(), cfg, appToStart, verbose, force)
		},
		ValidArgsFunction: completion.ApplicationNames(cfg),
	}

	cmd.Flags().BoolVarP(&verbose, "verbose", "v", false, "Enable verbose output")
	cmd.Flags().BoolVarP(&force, "force", "f", false, "Always stop and start the app, even if a quicker reload would be possible")

	return cmd
}

func restartHandler(ctx context.Context, cfg config.Configuration, app app.ArduinoApp, verbose, force bool) error {
	out, _, getResult := feedback.OutputStreams()

	err := orchestrator.RestartApp(
		ctx,
		servicelocator.GetDockerClient(),
		servicelocator.GetProvisioner(),
		servicelocator.GetModelsIndex(),
		servicelocator.GetBricksLoader(),
		servicelocator.GetServicesIndex(),
		app,
		cfg,
		servicelocator.GetPlatform(),
		verbose,
		force,
		func(message orchestrator.StreamMessage) {
			switch message.GetType() {
			case orchestrator.ProgressType:
				fmt.Fprintf(out, "Progress[%s]: %.0f%%\n", message.GetProgress().Name, message.GetProgress().Progress)
			case orchestrator.InfoType:
				fmt.Fprintln(out, "[INFO]", message.GetData())
			}
		},
	)
	if err != nil {
		feedback.Fatal(fmt.Sprintf("[ERROR] %s", err.Error()), feedback.ErrGeneric)
	}

	outputResult := getResult()
	feedback.PrintResult(restartAppResult{
		AppName: app.Name,
		Status:  "restarted",
		Output:  outputResult,
	})

	return nil
}

type restartAppResult struct {
	AppName string                        `json:"app_name"`
	Status  string                        `json:"status"`
	Output  *feedback.OutputStreamsResult `json:"output,omitempty"`
}

func (r restartAppResult) String() string {
	return fmt.Sprintf("✓ App %q restarted successfully", r.AppName)
}

func (r restartAppResult) Data() any {
	return r
}
