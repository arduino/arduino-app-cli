// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package completion

import (
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/arduino/arduino-app-cli/cmd/arduino-app-cli/internal/cmdutil"
	"github.com/arduino/arduino-app-cli/cmd/arduino-app-cli/internal/servicelocator"
	"github.com/arduino/arduino-app-cli/cmd/feedback"
	"github.com/arduino/arduino-app-cli/internal/appbook"
	"github.com/arduino/arduino-app-cli/internal/orchestrator"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/app"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricks"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/config"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/modelsindex"
)

func NewCompletionCommand() *cobra.Command {
	completionCmd := &cobra.Command{
		Use:       "completion [bash|zsh|fish|powershell]",
		ValidArgs: []string{"bash", "zsh", "fish", "powershell"},
		Args:      cobra.ExactArgs(1),
		Short:     "Generates completion scripts",
		Long:      "Generates completion scripts for various shells",
		Example: "  " + os.Args[0] + " completion bash > completion.sh\n" +
			"  " + "source completion.sh",
		RunE: func(cmd *cobra.Command, args []string) error {
			stdout, _, err := feedback.DirectStreams()
			if err != nil {
				feedback.Fatal(err.Error(), feedback.ErrBadArgument)
				return nil
			}
			completionNoDesc, _ := cmd.Flags().GetBool("no-descriptions")

			shell := args[0]
			switch shell {
			case "bash":
				return cmd.Root().GenBashCompletionV2(stdout, !completionNoDesc)
			case "zsh":
				if completionNoDesc {
					return cmd.Root().GenZshCompletionNoDesc(stdout)
				}
				return cmd.Root().GenZshCompletion(stdout)
			case "fish":
				return cmd.Root().GenFishCompletion(stdout, !completionNoDesc)
			case "powershell":
				return cmd.Root().GenPowerShellCompletion(stdout)
			default:
				return cmd.Usage() // Handle invalid shell argument
			}
		},
	}

	completionCmd.Flags().Bool("no-descriptions", false, "Disable completion description for shells that support it")

	return completionCmd
}

func ApplicationNames(cfg config.Configuration) cobra.CompletionFunc {
	return ApplicationNamesWithFilterFunc(cfg, func(_ appbook.AppInfo) bool { return true })
}

func ApplicationNamesWithFilterFunc(cfg config.Configuration, filter func(apps appbook.AppInfo) bool) cobra.CompletionFunc {
	return func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		apps, err := orchestrator.ListApps(cmd.Context(),
			servicelocator.GetDockerClient(),
			appbook.ListAppRequest{
				ShowExamples: true,
				ShowApps:     true,
				ShowReleases: true,
			},
			servicelocator.GetAppIDProvider(),
			servicelocator.GetBricksIndex(),
			cfg,
			servicelocator.GetPlatform(),
		)
		if err != nil {
			return nil, cobra.ShellCompDirectiveError
		}

		var res []string
		for _, a := range apps.Apps {
			if filter(a) {
				res = append(res, cmdutil.IDToAlias(a.ID))
			}
		}
		return res, cobra.ShellCompDirectiveDefault
	}
}

func ModelIDs() cobra.CompletionFunc {
	return ModelIDsWithFilterFunc(func(_ modelsindex.AIModel) bool { return true })
}

func ModelIDsWithFilterFunc(filter func(model modelsindex.AIModel) bool) cobra.CompletionFunc {
	return func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		models, err := servicelocator.GetModelsIndex().NewLookup().All(cmd.Context())
		if err != nil {
			return nil, cobra.ShellCompDirectiveError
		}

		var res []string
		for _, m := range models {
			if filter(m) {
				res = append(res, m.ID)
			}
		}
		return res, cobra.ShellCompDirectiveNoFileComp
	}
}

// BrickIDs completes the ids of the installed bricks.
func BrickIDs() cobra.CompletionFunc {
	return BrickIDsWithFilterFunc(func(b bricks.BrickListItem) bool { return b.IsInstalled() })
}

// AppBrickIDs are the bricks the app can be given and does not list yet: its local ones,
// the built-in ones and the ones of the bricks index, with or without a version.
func AppBrickIDs(appRef, toComplete string) ([]string, cobra.ShellCompDirective) {
	arduinoApp, ok := loadApp(appRef)
	if !ok {
		return nil, cobra.ShellCompDirectiveError
	}

	listed := func(id string) bool {
		return slices.ContainsFunc(arduinoApp.Descriptor.Bricks, func(b app.Brick) bool { return b.ID == id })
	}
	var refs []string
	for _, brick := range arduinoApp.Bricks(servicelocator.GetBricksIndex()).AppBricks {
		if !listed(brick.ID) {
			refs = append(refs, brick.ID)
		}
	}
	for _, brick := range servicelocator.GetBrickService().List(servicelocator.GetPlatform()).Bricks {
		if listed(brick.ID) || slices.Contains(refs, brick.ID) {
			continue
		}
		refs = append(refs, brick.ID)
		// The versions only once the id is typed, so the list stays short.
		if strings.HasPrefix(toComplete, brick.ID) {
			for _, v := range brick.Versions {
				refs = append(refs, brick.ID+"@"+v.Version)
			}
		}
	}
	return refs, cobra.ShellCompDirectiveNoFileComp
}

// AppListedBrickIDs are the bricks the app already lists in its descriptor.
func AppListedBrickIDs(appRef string) ([]string, cobra.ShellCompDirective) {
	arduinoApp, ok := loadApp(appRef)
	if !ok {
		return nil, cobra.ShellCompDirectiveError
	}

	var ids []string
	for _, brick := range arduinoApp.Descriptor.Bricks {
		ids = append(ids, brick.ID)
	}
	return ids, cobra.ShellCompDirectiveNoFileComp
}

func loadApp(appRef string) (app.ArduinoApp, bool) {
	id, err := servicelocator.GetAppIDProvider().ParseID(appRef)
	if err != nil {
		return app.ArduinoApp{}, false
	}
	arduinoApp, err := app.Load(id.ToPath())
	return arduinoApp, err == nil
}

func BrickIDsWithFilterFunc(filter func(apps bricks.BrickListItem) bool) cobra.CompletionFunc {
	return func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		brickList := servicelocator.GetBrickService().List(servicelocator.GetPlatform())

		var res []string
		for _, brick := range brickList.Bricks {
			if filter(brick) {
				res = append(res, brick.ID)
			}
		}
		return res, cobra.ShellCompDirectiveNoFileComp
	}
}
