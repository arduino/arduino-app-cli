// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package app

import (
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/arduino/arduino-app-cli/cmd/arduino-app-cli/completion"
	"github.com/arduino/arduino-app-cli/cmd/arduino-app-cli/internal/servicelocator"
	"github.com/arduino/arduino-app-cli/cmd/feedback"
	"github.com/arduino/arduino-app-cli/internal/orchestrator"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/app"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricks"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/config"
)

func newCreateCmd(cfg config.Configuration) *cobra.Command {
	var (
		icon        string
		description string
		brickIDs    []string
		noSketch    bool
		fromApp     string
	)

	cmd := &cobra.Command{
		Use:   "new name",
		Short: "Creates a new Arduino App",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			return createHandler(cfg, name, icon, description, brickIDs, noSketch, fromApp)
		},
		ValidArgsFunction: cobra.NoFileCompletions,
	}

	cmd.Flags().StringVarP(&icon, "icon", "i", "", "Icon for the app")
	cmd.Flags().StringVarP(&description, "description", "d", "", "Description for the app")
	cmd.Flags().StringVarP(&fromApp, "from-app", "", "", "Create the new app from an existing app, example or App Release (path or ID)")
	cmd.Flags().StringSliceVarP(&brickIDs, "bricks", "b", []string{},
		"Comma-separated list of bricks to include in the app, as ID or ID@VERSION to pin a brick to a version (can be repeated)")
	cmd.Flags().BoolVarP(&noSketch, "no-sketch", "", false, "Do not include Sketch files")

	_ = cmd.RegisterFlagCompletionFunc("bricks", completion.BrickIDsWithFilterFunc(func(b bricks.BrickListItem) bool {
		// The bricks of the index that are not installed are installed when the app starts.
		return !slices.Contains(brickIDs, b.ID)
	}))
	_ = cmd.RegisterFlagCompletionFunc("from-app", completion.ApplicationNames(cfg))

	return cmd
}

func createHandler(
	cfg config.Configuration,
	name string,
	icon string,
	description string,
	bricks []string,
	noSketch bool,
	fromApp string,
) error {
	if fromApp != "" {
		id, err := servicelocator.GetAppIDProvider().ParseID(fromApp)
		if err != nil {
			feedback.Fatal(err.Error(), feedback.ErrBadArgument)
			return nil
		}

		resp, err := orchestrator.CloneApp(orchestrator.CloneAppRequest{
			Name:   &name,
			FromID: id,
		}, servicelocator.GetAppIDProvider(), cfg)
		if err != nil {
			feedback.Fatal(err.Error(), feedback.ErrGeneric)
			return nil
		}
		dst := resp.ID.ToPath()

		feedback.PrintResult(createAppResult{
			Result:  "ok",
			Message: "App created successfully",
			Path:    dst.String(),
		})

	} else {
		appBricks := make([]app.Brick, 0, len(bricks))
		for _, ref := range bricks {
			brick, err := parseBrickReference(ref)
			if err != nil {
				feedback.Fatal(err.Error(), feedback.ErrBadArgument)
				return nil
			}
			appBricks = append(appBricks, brick)
		}

		resp, err := orchestrator.CreateApp(orchestrator.CreateAppRequest{
			Name:        name,
			Icon:        icon,
			Description: description,
			Bricks:      appBricks,
			SkipSketch:  noSketch,
		}, servicelocator.GetBricksIndex(), servicelocator.GetAppIDProvider(), cfg)
		if err != nil {
			feedback.Fatal(err.Error(), feedback.ErrGeneric)
			return nil
		}
		feedback.PrintResult(createAppResult{
			Result:  "ok",
			Message: "App created successfully",
			Path:    resp.ID.ToPath().String(),
		})
	}
	return nil
}

// parseBrickReference splits a brick given as ID or ID@VERSION. The id and the version are
// checked when the app is created.
func parseBrickReference(ref string) (app.Brick, error) {
	id, version, pinned := strings.Cut(ref, "@")
	if pinned && version == "" {
		return app.Brick{}, fmt.Errorf("invalid brick %q: missing version after '@'", ref)
	}
	return app.Brick{ID: id, Version: version}, nil
}

type createAppResult struct {
	Path    string `json:"path"`
	Message string `json:"message"`
	Result  string `json:"result"`
}

func (r createAppResult) String() string {
	return fmt.Sprintf("%s: %s (%s)", r.Message, r.Path, r.Result)
}

func (r createAppResult) Data() any {
	return r
}
