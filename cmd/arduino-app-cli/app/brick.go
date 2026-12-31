// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/arduino/go-paths-helper"
	"github.com/spf13/cobra"

	"github.com/arduino/arduino-app-cli/cmd/arduino-app-cli/completion"
	"github.com/arduino/arduino-app-cli/cmd/arduino-app-cli/internal/servicelocator"
	"github.com/arduino/arduino-app-cli/cmd/feedback"
	"github.com/arduino/arduino-app-cli/internal/orchestrator"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/app"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/app/generator"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricks"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricksindex"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/config"
)

func newBrickCmd(cfg config.Configuration) *cobra.Command {
	brickCmd := &cobra.Command{
		Use:   "brick",
		Short: "Manage the bricks of an Arduino App",
	}

	brickCmd.AddCommand(newBrickNewCmd(cfg))
	brickCmd.AddCommand(newBrickAddCmd(cfg))
	brickCmd.AddCommand(newBrickRemoveCmd(cfg))
	brickCmd.AddCommand(newBrickConfigCmd(cfg))

	return brickCmd
}

func newBrickNewCmd(cfg config.Configuration) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "new app_path name",
		Short: "Create a local brick in an Arduino App",
		Long: `Create a local brick in an Arduino App.

The brick is generated in the bricks folder of the app. Add it to the app with
"app brick add", and edit its brick_compose.yaml for the containers it needs.`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			brickNewHandler(args[0], args[1])
			return nil
		},
		ValidArgsFunction: func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
			if len(args) == 0 {
				return completion.ApplicationNamesWithFilterFunc(cfg, func(a orchestrator.AppInfo) bool { return !a.Example && !a.Release })(cmd, args, toComplete)
			}
			return nil, cobra.ShellCompDirectiveNoFileComp
		},
	}

	return cmd
}

func brickNewHandler(appRef, name string) {
	arduinoApp, err := Load(appRef)
	if err != nil {
		feedback.Fatal(err.Error(), feedback.ErrBadArgument)
	}
	// A release is what a build froze: it takes no new brick.
	editableApp, err := arduinoApp.GetAsEditable()
	if err != nil {
		feedback.Fatal(err.Error(), feedback.ErrBadArgument)
	}

	id, err := generator.UniqueBrickIDFromName(editableApp, name, "")
	if err != nil {
		feedback.Fatal(err.Error(), feedback.ErrBadArgument)
	}
	if err := generator.GenerateLocalBrick(editableApp, id, name); err != nil {
		if errors.Is(err, generator.ErrBrickAlreadyExists) {
			feedback.Fatal(fmt.Sprintf("A local brick with id %q already exists", id), feedback.ErrBadArgument)
		}
		feedback.Fatal(fmt.Sprintf("Cannot create the brick: %s", err), feedback.ErrGeneric)
	}

	// The path the editor shows, not the absolute one.
	feedback.PrintResult(brickNewResult{Brick: id, Path: paths.New("bricks", id).String(), app: appRef})
}

type brickNewResult struct {
	Brick string `json:"brick"`
	Path  string `json:"path"`

	// The app as the user named it, a path or an id: the hint must repeat it.
	app string
}

func (r brickNewResult) String() string {
	// The brick is ignored until the app lists it.
	return fmt.Sprintf("✓ Created brick %s in %s\n"+
		"  Add it to the app: arduino-app-cli app brick add %s %s",
		r.Brick, r.Path, r.app, r.Brick)
}

func (r brickNewResult) Data() any {
	return r
}

func newBrickAddCmd(cfg config.Configuration) *cobra.Command {
	return &cobra.Command{
		Use:   "add app_path brick_id[@version]",
		Short: "Add a brick to an Arduino App",
		Long: `Add a brick to an Arduino App.

The brick is a local brick of the app, a built-in brick or a brick of the bricks
index. A brick of the bricks index can be pinned to a version.`,
		Example: "  arduino-app-cli app brick add my-app arduino:web_ui\n" +
			"  arduino-app-cli app brick add my-app acme:camera@1.0.0",
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			brickAddHandler(cmd.Context(), args[0], args[1])
			return nil
		},
		ValidArgsFunction: func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
			switch len(args) {
			case 0:
				return completion.ApplicationNamesWithFilterFunc(cfg, func(a orchestrator.AppInfo) bool { return !a.Example && !a.Release })(cmd, args, toComplete)
			case 1:
				return completion.AppBrickIDs(args[0], toComplete)
			}
			return nil, cobra.ShellCompDirectiveNoFileComp
		},
	}
}

func brickAddHandler(ctx context.Context, appRef, brickRef string) {
	arduinoApp, err := Load(appRef)
	if err != nil {
		feedback.Fatal(err.Error(), feedback.ErrBadArgument)
	}
	editable, err := arduinoApp.GetAsEditable()
	if err != nil {
		feedback.Fatal(err.Error(), feedback.ErrBadArgument)
	}

	// A local brick id has no namespace, so the reference is not parsed as an index one.
	brickID, version, _ := strings.Cut(brickRef, "@")
	if slices.ContainsFunc(arduinoApp.Descriptor.Bricks, func(b app.Brick) bool { return b.ID == brickID }) {
		feedback.Fatal(fmt.Sprintf("The app already lists the brick %q\n"+
			"  Configure it: arduino-app-cli app brick config %s %s\n"+
			"  Remove it:    arduino-app-cli app brick remove %s %s",
			brickID, appRef, brickID, appRef, brickID), feedback.ErrBadArgument)
	}

	req := bricks.BrickCreateUpdateRequest{ID: brickID}
	if version != "" {
		req.Version = &version
	}
	err = servicelocator.GetBrickService().BrickCreate(ctx, req, editable)
	switch {
	case errors.Is(err, bricksindex.ErrInvalidAppBrick):
		feedback.Fatal(fmt.Sprintf("Cannot add the brick: %s", err), feedback.ErrBadArgument)
	case err != nil:
		feedback.Fatal(fmt.Sprintf("Cannot add the brick: %s", err), feedback.ErrGeneric)
	}

	feedback.PrintResult(brickAddResult{Brick: brickID, Version: version})
}

type brickAddResult struct {
	Brick   string `json:"brick"`
	Version string `json:"version,omitempty"`
}

func (r brickAddResult) String() string {
	if r.Version != "" {
		return fmt.Sprintf("✓ Added brick %s@%s", r.Brick, r.Version)
	}
	return "✓ Added brick " + r.Brick
}

func (r brickAddResult) Data() any {
	return r
}

func newBrickRemoveCmd(cfg config.Configuration) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "remove app_path brick_id",
		Short: "Remove a brick from an Arduino App",
		Long: `Remove a brick from an Arduino App.

The brick is removed from the app descriptor. The folder of a local brick stays
where it is, so the app can take it back.`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			brickRemoveHandler(args[0], args[1])
			return nil
		},
		ValidArgsFunction: func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
			switch len(args) {
			case 0:
				return completion.ApplicationNamesWithFilterFunc(cfg, func(a orchestrator.AppInfo) bool { return !a.Example && !a.Release })(cmd, args, toComplete)
			case 1:
				return completion.AppListedBrickIDs(args[0])
			}
			return nil, cobra.ShellCompDirectiveNoFileComp
		},
	}

	return cmd
}

func brickRemoveHandler(appRef, brickID string) {
	arduinoApp, err := Load(appRef)
	if err != nil {
		feedback.Fatal(err.Error(), feedback.ErrBadArgument)
	}
	editable, err := arduinoApp.GetAsEditable()
	if err != nil {
		feedback.Fatal(err.Error(), feedback.ErrBadArgument)
	}

	err = servicelocator.GetBrickService().BrickDelete(editable, brickID)
	switch {
	case errors.Is(err, bricks.ErrBrickNotFound):
		feedback.Fatal(fmt.Sprintf("The app does not list the brick %q", brickID), feedback.ErrBadArgument)
	case err != nil:
		feedback.Fatal(fmt.Sprintf("Cannot remove the brick: %s", err), feedback.ErrGeneric)
	}

	feedback.PrintResult(brickRemoveResult{Brick: brickID})
}

type brickRemoveResult struct {
	Brick string `json:"brick"`
}

func (r brickRemoveResult) String() string {
	return fmt.Sprintf("✓ Removed brick %s", r.Brick)
}

func (r brickRemoveResult) Data() any {
	return r
}

func newBrickConfigCmd(cfg config.Configuration) *cobra.Command {
	var model string
	cmd := &cobra.Command{
		Use:   "config app_path brick_id name[=value] [name[=value] ...]",
		Short: "Set the value of a brick's variables in an Arduino App",
		Long: `Set the value of a brick's variables in an Arduino App.

Variables given as "name" without a value will be prompted for a value on the terminal.
Variables given as "name=value" will be changed, without any prompt.
Variables given as "name=" with an empty value will be cleared, without any prompt.

On an App Release, only secret variables can be changed.`,
		Args: cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			brickConfigHandler(cmd.Context(), args[0], args[1], args[2:], model)
			return nil
		},
		ValidArgsFunction: func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
			switch len(args) {
			case 0:
				return completion.ApplicationNamesWithFilterFunc(cfg, func(a orchestrator.AppInfo) bool { return !a.Example })(cmd, args, toComplete)
			case 1:
				// Only a brick the app lists can be configured.
				return completion.AppListedBrickIDs(args[0])
			}
			return nil, cobra.ShellCompDirectiveNoFileComp
		},
	}

	cmd.Flags().StringVar(&model, "model", "", "The AI model the brick runs, by id")

	return cmd
}

func brickConfigHandler(ctx context.Context, appRef, brickID string, variableArgs []string, model string) {
	arduinoApp, err := Load(appRef)
	if err != nil {
		feedback.Fatal(err.Error(), feedback.ErrBadArgument)
	}

	brick, ok := arduinoApp.FindBrick(arduinoApp.Bricks(servicelocator.GetBricksIndex()), brickID)
	if !ok {
		feedback.Fatal(fmt.Sprintf("Cannot find the brick with ID %q", brickID), feedback.ErrBadArgument)
	}

	// Check that all requested variables exists
	for _, arg := range variableArgs {
		name, _, _ := strings.Cut(arg, "=")
		if name == "" {
			feedback.Fatal(fmt.Sprintf("%q is not a variable name", arg), feedback.ErrBadArgument)
		}
		if _, ok := brick.GetVariable(name); !ok {
			feedback.Fatal(fmt.Sprintf("Variable %q does not exist on brick %q", name, brickID), feedback.ErrBadArgument)
		}
	}

	variables := make(map[string]string, len(variableArgs))
	for _, arg := range variableArgs {
		name, value, hasValue := strings.Cut(arg, "=")
		if !hasValue {
			var err error
			variable, _ := brick.GetVariable(name)
			value, err = feedback.InputUserField(name, variable.Secret)
			if err != nil {
				feedback.Fatal(fmt.Sprintf("cannot read value for %q: %v", name, err), feedback.ErrBadArgument)
			}
		}
		variables[name] = value
	}
	if len(variables) == 0 && model == "" {
		feedback.Fatal("give a variable or the model to change", feedback.ErrBadArgument)
	}

	req := bricks.BrickCreateUpdateRequest{ID: brickID, Variables: variables}
	if model != "" {
		req.Model = &model
	}
	err = servicelocator.GetBrickService().BrickUpdate(ctx, req, arduinoApp)
	switch {
	case errors.Is(err, bricks.ErrReleaseSecretsOnly), errors.Is(err, app.ErrReleaseReadOnly):
		feedback.Fatal(err.Error(), feedback.ErrBadArgument)
	case err != nil:
		feedback.Fatal(fmt.Sprintf("Cannot configure the brick: %s", err), feedback.ErrGeneric)
	}

	names := make([]string, 0, len(variables))
	for name := range variables {
		names = append(names, name)
	}
	slices.Sort(names)
	feedback.PrintResult(brickConfigResult{Brick: brickID, Variables: names, Model: model})
}

// The names are reported and never the values: a variable may be a secret, and a secret
// must not reach a log or a terminal that is scrolled back.
type brickConfigResult struct {
	Brick     string   `json:"brick"`
	Variables []string `json:"variables,omitempty"`
	Model     string   `json:"model,omitempty"`
}

func (r brickConfigResult) String() string {
	var changed []string
	if len(r.Variables) > 0 {
		changed = append(changed, strings.Join(r.Variables, ", "))
	}
	if r.Model != "" {
		changed = append(changed, "model "+r.Model)
	}
	return fmt.Sprintf("✓ Updated %s on brick %s", strings.Join(changed, " and "), r.Brick)
}

func (r brickConfigResult) Data() any {
	return r
}
