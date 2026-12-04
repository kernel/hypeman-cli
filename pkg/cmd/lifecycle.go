package cmd

import (
	"context"
	"fmt"
	"os"

	"github.com/kernel/hypeman-go"
	"github.com/kernel/hypeman-go/option"
	"github.com/kernel/hypeman-go/shared"
	"github.com/urfave/cli/v3"
)

var stopCmd = cli.Command{
	Name:      "stop",
	Usage:     "Stop an instance gracefully or force it to power off",
	ArgsUsage: "<instance>",
	Description: `The default is a graceful shutdown. Use --force when the guest state will be
discarded, for example before running hypeman snapshot restore.

After a forced stop, a macOS guest cannot be used for a stopped snapshot or
fork until you start it and stop it gracefully again.`,
	Flags: []cli.Flag{
		&cli.BoolFlag{
			Name:  "force",
			Usage: "Power off the VM without asking the guest to shut down",
		},
	},
	Action:          handleStop,
	HideHelpCommand: true,
}

var startCmd = cli.Command{
	Name:      "start",
	Usage:     "Start a stopped instance",
	ArgsUsage: "<instance>",
	Flags: []cli.Flag{
		&cli.StringSliceFlag{
			Name:  "entrypoint",
			Usage: "Override image entrypoint for this run (can be repeated for multiple args)",
		},
		&cli.StringSliceFlag{
			Name:  "cmd",
			Usage: "Override image CMD for this run (can be repeated for multiple args)",
		},
	},
	Action:          handleStart,
	HideHelpCommand: true,
}

var standbyCmd = cli.Command{
	Name:      "standby",
	Usage:     "Put an instance into standby (pause and snapshot)",
	ArgsUsage: "<instance>",
	Flags: []cli.Flag{
		&cli.BoolFlag{
			Name:  "compression-enabled",
			Usage: "Enable memory compression for this standby operation",
		},
		&cli.StringFlag{
			Name:  "compression-delay",
			Usage: `Delay before standby snapshot compression begins (e.g., "30s", "5m")`,
		},
		&cli.StringFlag{
			Name:  "compression-algorithm",
			Usage: `Compression algorithm: "zstd" or "lz4"`,
		},
		&cli.IntFlag{
			Name:  "compression-level",
			Usage: "Compression level (zstd: 1-19, lz4: 0-9)",
		},
	},
	Action:          handleStandby,
	HideHelpCommand: true,
}

var restoreCmd = cli.Command{
	Name:            "restore",
	Usage:           "Restore an instance from standby",
	ArgsUsage:       "<instance>",
	Description:     "Standby restore is not supported for every guest type; the command returns an error when unavailable.",
	Action:          handleRestore,
	HideHelpCommand: true,
}

func handleStop(ctx context.Context, cmd *cli.Command) error {
	args := cmd.Args().Slice()
	if len(args) < 1 {
		return fmt.Errorf("instance name or ID required\nUsage: hypeman stop [--force] <instance>")
	}

	client := hypeman.NewClient(getDefaultRequestOptions(cmd)...)

	instanceID, err := ResolveInstance(ctx, &client, args[0])
	if err != nil {
		return err
	}

	var opts []option.RequestOption
	if cmd.Root().Bool("debug") {
		opts = append(opts, debugMiddlewareOption)
	}

	params := hypeman.InstanceStopParams{}
	if cmd.IsSet("force") {
		params.Force = hypeman.Opt(cmd.Bool("force"))
	}

	fmt.Fprintf(os.Stderr, "Stopping %s...\n", args[0])

	instance, err := client.Instances.Stop(ctx, instanceID, params, opts...)
	if err != nil {
		return err
	}

	fmt.Fprintf(os.Stderr, "Stopped %s (state: %s)\n", instance.Name, instance.State)
	return nil
}

func handleStart(ctx context.Context, cmd *cli.Command) error {
	args := cmd.Args().Slice()
	if len(args) < 1 {
		return fmt.Errorf("instance name or ID required\nUsage: hypeman start <instance>")
	}

	client := hypeman.NewClient(getDefaultRequestOptions(cmd)...)

	instanceID, err := ResolveInstance(ctx, &client, args[0])
	if err != nil {
		return err
	}

	var opts []option.RequestOption
	if cmd.Root().Bool("debug") {
		opts = append(opts, debugMiddlewareOption)
	}

	params := hypeman.InstanceStartParams{}

	if entrypoint := cmd.StringSlice("entrypoint"); len(entrypoint) > 0 {
		params.Entrypoint = entrypoint
	}
	if cmdArgs := cmd.StringSlice("cmd"); len(cmdArgs) > 0 {
		params.Cmd = cmdArgs
	}

	fmt.Fprintf(os.Stderr, "Starting %s...\n", args[0])

	instance, err := client.Instances.Start(ctx, instanceID, params, opts...)
	if err != nil {
		return err
	}

	fmt.Fprintf(os.Stderr, "Started %s (state: %s)\n", instance.Name, instance.State)
	return nil
}

func handleStandby(ctx context.Context, cmd *cli.Command) error {
	args := cmd.Args().Slice()
	if len(args) < 1 {
		return fmt.Errorf("instance name or ID required\nUsage: hypeman standby <instance>")
	}

	client := hypeman.NewClient(getDefaultRequestOptions(cmd)...)

	instanceID, err := ResolveInstance(ctx, &client, args[0])
	if err != nil {
		return err
	}

	var opts []option.RequestOption
	if cmd.Root().Bool("debug") {
		opts = append(opts, debugMiddlewareOption)
	}

	params := hypeman.InstanceStandbyParams{}
	if cmd.IsSet("compression-enabled") || cmd.IsSet("compression-delay") || cmd.IsSet("compression-algorithm") || cmd.IsSet("compression-level") {
		request := hypeman.StandbyInstanceRequestParam{}
		if delay := cmd.String("compression-delay"); delay != "" {
			request.CompressionDelay = hypeman.Opt(delay)
		}
		if cmd.IsSet("compression-enabled") || cmd.IsSet("compression-algorithm") || cmd.IsSet("compression-level") {
			compression := shared.SnapshotCompressionConfigParam{
				Enabled: cmd.Bool("compression-enabled"),
			}
			if !cmd.IsSet("compression-enabled") {
				compression.Enabled = true
			}
			if cmd.IsSet("compression-level") {
				compression.Level = hypeman.Opt(int64(cmd.Int("compression-level")))
			}
			if algorithm := cmd.String("compression-algorithm"); algorithm != "" {
				parsedAlgorithm, err := parseSnapshotCompressionAlgorithm(algorithm)
				if err != nil {
					return err
				}
				compression.Algorithm = parsedAlgorithm
			}
			request.Compression = compression
		}
		params.StandbyInstanceRequest = request
	}

	fmt.Fprintf(os.Stderr, "Putting %s into standby...\n", args[0])

	instance, err := client.Instances.Standby(ctx, instanceID, params, opts...)
	if err != nil {
		return err
	}

	fmt.Fprintf(os.Stderr, "Standby %s (state: %s)\n", instance.Name, instance.State)
	return nil
}

func handleRestore(ctx context.Context, cmd *cli.Command) error {
	args := cmd.Args().Slice()
	if len(args) < 1 {
		return fmt.Errorf("instance name or ID required\nUsage: hypeman restore <instance>")
	}

	client := hypeman.NewClient(getDefaultRequestOptions(cmd)...)

	instanceID, err := ResolveInstance(ctx, &client, args[0])
	if err != nil {
		return err
	}

	var opts []option.RequestOption
	if cmd.Root().Bool("debug") {
		opts = append(opts, debugMiddlewareOption)
	}

	fmt.Fprintf(os.Stderr, "Restoring %s from standby...\n", args[0])

	instance, err := client.Instances.Restore(ctx, instanceID, opts...)
	if err != nil {
		return err
	}

	fmt.Fprintf(os.Stderr, "Restored %s (state: %s)\n", instance.Name, instance.State)
	return nil
}
