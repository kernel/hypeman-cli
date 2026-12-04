package cmd

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/kernel/hypeman-cli/lib/compose"
	"github.com/kernel/hypeman-go"
	"github.com/kernel/hypeman-go/option"
	"github.com/tidwall/gjson"
	"github.com/urfave/cli/v3"
)

var updateCmd = cli.Command{
	Name:  "update",
	Usage: "Update specific mutable instance configuration",
	Description: `Update mutable instance settings that have dedicated update flows.

Currently supported:
  hypeman update auto-standby <instance> --enabled --idle-timeout 10m
  hypeman update egress-credentials <instance> --env KEY=VALUE
  hypeman update expiration <instance> --ttl 2h
  hypeman update health-check <instance> --type http --http-port 8080
  hypeman update network <instance> --bandwidth-down 1Gbps --bandwidth-up 500Mbps
  hypeman update restart-policy <instance> --policy on_failure --max-attempts 5`,
	Commands: []*cli.Command{
		&updateAutoStandbyCmd,
		&updateEgressCredentialsCmd,
		&updateExpirationCmd,
		&updateHealthCheckCmd,
		&updateNetworkCmd,
		&updateRestartPolicyCmd,
	},
	HideHelpCommand: true,
}

var updateAutoStandbyCmd = cli.Command{
	Name:      "auto-standby",
	Usage:     "Update the auto-standby policy for an instance",
	ArgsUsage: "<instance>",
	Description: `Omitted settings stay unchanged. The values passed for an ignore flag replace
that list. Pass an empty value (--ignore-destination-port '' or
--ignore-source-cidr '') to clear a list.

Use --enabled=false to disable auto-standby without losing the idle timeout or
ignore lists. Pass --enabled by itself to re-enable the saved policy.`,
	Flags: []cli.Flag{
		&cli.BoolFlag{
			Name:        "enabled",
			Usage:       "Enable or disable Linux-only automatic standby based on inbound TCP activity",
			HideDefault: true,
		},
		&cli.StringFlag{
			Name:  "idle-timeout",
			Usage: `How long the instance must be idle before entering standby (e.g., "10m")`,
		},
		&cli.StringSliceFlag{
			Name:  "ignore-destination-port",
			Usage: "Set the list of TCP destination ports that do not keep the instance awake (repeatable)",
		},
		&cli.StringSliceFlag{
			Name:  "ignore-source-cidr",
			Usage: "Set the list of client CIDRs that do not keep the instance awake (repeatable)",
		},
	},
	Action:          handleUpdateAutoStandby,
	HideHelpCommand: true,
}

var updateEgressCredentialsCmd = cli.Command{
	Name:      "egress-credentials",
	Usage:     "Rotate env-backed credentials for existing mediated egress bindings",
	ArgsUsage: "<instance>",
	Flags: []cli.Flag{
		&cli.StringSliceFlag{
			Name:    "env",
			Aliases: []string{"e"},
			Usage:   "Update a bound credential env value (KEY=VALUE, can be repeated)",
		},
	},
	Action:          handleUpdate,
	HideHelpCommand: true,
}

var updateExpirationCmd = cli.Command{
	Name:      "expiration",
	Usage:     "Update the automatic expiration deadline for an instance",
	ArgsUsage: "<instance>",
	Description: `Set or clear the automatic expiration deadline for an instance.

TTL values are relative to when the update is committed, and the API rejects
expiration updates made after the current deadline has already passed.

Examples:
  hypeman update expiration my-instance --ttl 2h
  hypeman update expiration my-instance --expires-at 2026-01-02T15:04:05Z
  hypeman update expiration my-instance --ttl 0s`,
	Flags:           expirationFlags(""),
	Action:          handleUpdateExpiration,
	HideHelpCommand: true,
}

var updateHealthCheckCmd = cli.Command{
	Name:            "health-check",
	Usage:           "Update the workload health check policy for an instance",
	ArgsUsage:       "<instance>",
	Flags:           healthCheckFlags(""),
	Action:          handleUpdateHealthCheck,
	HideHelpCommand: true,
}

var updateNetworkCmd = cli.Command{
	Name:      "network",
	Usage:     "Update an instance's network bandwidth limits",
	ArgsUsage: "<instance>",
	Description: `Set one or both bandwidth limits. Limits must be greater than zero; omitted
limits stay unchanged.

Changes take effect immediately for running, initializing, and paused instances.
Stopped instances apply them on the next hypeman start; standby instances on
the next hypeman restore. Other states are not supported. Increases require
available host network capacity.`,
	Flags: []cli.Flag{
		&cli.StringFlag{
			Name:  "bandwidth-down",
			Usage: `Download limit from the external network to the VM (e.g., "1Gbps", "125MB/s")`,
		},
		&cli.StringFlag{
			Name:  "bandwidth-up",
			Usage: `Upload limit from the VM to the external network (e.g., "1Gbps", "125MB/s")`,
		},
	},
	Action:          handleUpdateNetwork,
	HideHelpCommand: true,
}

var updateRestartPolicyCmd = cli.Command{
	Name:            "restart-policy",
	Usage:           "Update the restart supervision policy for an instance",
	ArgsUsage:       "<instance>",
	Flags:           restartPolicyFlags(""),
	Action:          handleUpdateRestartPolicy,
	HideHelpCommand: true,
}

func handleUpdateAutoStandby(ctx context.Context, cmd *cli.Command) error {
	args := cmd.Args().Slice()
	if len(args) < 1 {
		return fmt.Errorf("instance ID or name required\nUsage: hypeman update auto-standby <instance> [flags]")
	}

	policy, policySet, err := buildAutoStandbyPolicy(cmd, "")
	if err != nil {
		return err
	}
	if !policySet {
		return fmt.Errorf("at least one auto-standby flag is required")
	}

	client := hypeman.NewClient(getDefaultRequestOptions(cmd)...)
	instanceID, err := ResolveInstance(ctx, &client, args[0])
	if err != nil {
		return err
	}

	params := hypeman.InstanceUpdateParams{
		AutoStandby: policy,
	}

	var opts []option.RequestOption
	if cmd.Root().Bool("debug") {
		opts = append(opts, debugMiddlewareOption)
	}

	format := cmd.Root().String("format")
	transform := cmd.Root().String("transform")

	if format != "auto" {
		var res []byte
		opts = append(opts, option.WithResponseBodyInto(&res))
		_, err := client.Instances.Update(ctx, instanceID, params, opts...)
		if err != nil {
			return err
		}
		obj := gjson.ParseBytes(res)
		return ShowJSON(os.Stdout, "update auto-standby", obj, format, transform)
	}

	fmt.Fprintf(os.Stderr, "Updating auto-standby for %s...\n", args[0])

	instance, err := client.Instances.Update(ctx, instanceID, params, opts...)
	if err != nil {
		return err
	}
	fmt.Println(instance.ID)
	return nil
}

func handleUpdateExpiration(ctx context.Context, cmd *cli.Command) error {
	args := cmd.Args().Slice()
	if len(args) < 1 {
		return fmt.Errorf("instance ID or name required\nUsage: hypeman update expiration <instance> [flags]")
	}

	expiration, set, err := parseExpirationInput(cmd, "")
	if err != nil {
		return err
	}
	if !set {
		return fmt.Errorf("one of --ttl or --expires-at is required")
	}

	client := hypeman.NewClient(getDefaultRequestOptions(cmd)...)
	instanceID, err := ResolveInstance(ctx, &client, args[0])
	if err != nil {
		return err
	}

	params := hypeman.InstanceUpdateParams{
		Ttl:       expiration.TTL,
		ExpiresAt: expiration.ExpiresAt,
	}

	var opts []option.RequestOption
	if cmd.Root().Bool("debug") {
		opts = append(opts, debugMiddlewareOption)
	}

	format := cmd.Root().String("format")
	transform := cmd.Root().String("transform")

	if format != "auto" {
		var res []byte
		opts = append(opts, option.WithResponseBodyInto(&res))
		_, err := client.Instances.Update(ctx, instanceID, params, opts...)
		if err != nil {
			return err
		}
		obj := gjson.ParseBytes(res)
		return ShowJSON(os.Stdout, "update expiration", obj, format, transform)
	}

	fmt.Fprintf(os.Stderr, "Updating expiration for %s...\n", args[0])

	instance, err := client.Instances.Update(ctx, instanceID, params, opts...)
	if err != nil {
		return err
	}
	fmt.Println(instance.ID)
	return nil
}

func handleUpdateHealthCheck(ctx context.Context, cmd *cli.Command) error {
	args := cmd.Args().Slice()
	if len(args) < 1 {
		return fmt.Errorf("instance ID or name required\nUsage: hypeman update health-check <instance> [flags]")
	}

	input, set, err := parseHealthCheckInput(cmd, "")
	if err != nil {
		return err
	}
	if !set {
		return fmt.Errorf("at least one health-check flag is required")
	}

	client := hypeman.NewClient(getDefaultRequestOptions(cmd)...)
	instanceID, err := ResolveInstance(ctx, &client, args[0])
	if err != nil {
		return err
	}

	params := hypeman.InstanceUpdateParams{
		HealthCheck: compose.BuildHealthCheckParam(input),
	}

	var opts []option.RequestOption
	if cmd.Root().Bool("debug") {
		opts = append(opts, debugMiddlewareOption)
	}

	format := cmd.Root().String("format")
	transform := cmd.Root().String("transform")

	if format != "auto" {
		var res []byte
		opts = append(opts, option.WithResponseBodyInto(&res))
		_, err := client.Instances.Update(ctx, instanceID, params, opts...)
		if err != nil {
			return err
		}
		obj := gjson.ParseBytes(res)
		return ShowJSON(os.Stdout, "update health-check", obj, format, transform)
	}

	fmt.Fprintf(os.Stderr, "Updating health-check for %s...\n", args[0])

	instance, err := client.Instances.Update(ctx, instanceID, params, opts...)
	if err != nil {
		return err
	}
	fmt.Println(instance.ID)
	return nil
}

func handleUpdateNetwork(ctx context.Context, cmd *cli.Command) error {
	if cmd.NArg() != 1 {
		return fmt.Errorf("one instance ID or name required\nUsage: hypeman update network <instance> [flags]")
	}
	if !cmd.IsSet("bandwidth-down") && !cmd.IsSet("bandwidth-up") {
		return fmt.Errorf("at least one of --bandwidth-down or --bandwidth-up is required")
	}

	var params hypeman.InstanceUpdateParams
	if cmd.IsSet("bandwidth-down") {
		limit := cmd.String("bandwidth-down")
		if strings.TrimSpace(limit) == "" {
			return fmt.Errorf("--bandwidth-down requires a bandwidth limit")
		}
		params.Network.BandwidthDownload = hypeman.Opt(limit)
	}
	if cmd.IsSet("bandwidth-up") {
		limit := cmd.String("bandwidth-up")
		if strings.TrimSpace(limit) == "" {
			return fmt.Errorf("--bandwidth-up requires a bandwidth limit")
		}
		params.Network.BandwidthUpload = hypeman.Opt(limit)
	}

	instance := cmd.Args().First()
	client := hypeman.NewClient(getDefaultRequestOptions(cmd)...)
	instanceID, err := ResolveInstance(ctx, &client, instance)
	if err != nil {
		return err
	}

	var opts []option.RequestOption
	if cmd.Root().Bool("debug") {
		opts = append(opts, debugMiddlewareOption)
	}

	format := cmd.Root().String("format")
	if format == "auto" {
		fmt.Fprintf(os.Stderr, "Updating network bandwidth for %s...\n", instance)
	}
	updated, err := client.Instances.Update(ctx, instanceID, params, opts...)
	if err != nil {
		return err
	}
	if format != "auto" {
		return ShowJSON(os.Stdout, "update network", gjson.Parse(updated.RawJSON()), format, cmd.Root().String("transform"))
	}
	fmt.Println(updated.ID)
	return nil
}

func handleUpdateRestartPolicy(ctx context.Context, cmd *cli.Command) error {
	args := cmd.Args().Slice()
	if len(args) < 1 {
		return fmt.Errorf("instance ID or name required\nUsage: hypeman update restart-policy <instance> [flags]")
	}

	input, set := parseRestartPolicyInput(cmd, "")
	if !set {
		return fmt.Errorf("at least one restart-policy flag is required")
	}

	client := hypeman.NewClient(getDefaultRequestOptions(cmd)...)
	instanceID, err := ResolveInstance(ctx, &client, args[0])
	if err != nil {
		return err
	}

	params := hypeman.InstanceUpdateParams{
		RestartPolicy: compose.BuildRestartPolicyParam(input),
	}

	var opts []option.RequestOption
	if cmd.Root().Bool("debug") {
		opts = append(opts, debugMiddlewareOption)
	}

	format := cmd.Root().String("format")
	transform := cmd.Root().String("transform")

	if format != "auto" {
		var res []byte
		opts = append(opts, option.WithResponseBodyInto(&res))
		_, err := client.Instances.Update(ctx, instanceID, params, opts...)
		if err != nil {
			return err
		}
		obj := gjson.ParseBytes(res)
		return ShowJSON(os.Stdout, "update restart-policy", obj, format, transform)
	}

	fmt.Fprintf(os.Stderr, "Updating restart-policy for %s...\n", args[0])

	instance, err := client.Instances.Update(ctx, instanceID, params, opts...)
	if err != nil {
		return err
	}
	fmt.Println(instance.ID)
	return nil
}

func handleUpdate(ctx context.Context, cmd *cli.Command) error {
	args := cmd.Args().Slice()
	if len(args) < 1 {
		return fmt.Errorf("instance ID or name required\nUsage: hypeman update egress-credentials <instance> --env KEY=VALUE")
	}

	env, malformed := parseKeyValueSpecs(cmd.StringSlice("env"))
	for _, invalid := range malformed {
		fmt.Fprintf(os.Stderr, "Warning: ignoring malformed env entry: %s\n", invalid)
	}
	if len(env) == 0 {
		return fmt.Errorf("at least one bound credential --env KEY=VALUE entry is required")
	}

	client := hypeman.NewClient(getDefaultRequestOptions(cmd)...)
	instanceID, err := ResolveInstance(ctx, &client, args[0])
	if err != nil {
		return err
	}

	params := hypeman.InstanceUpdateParams{
		Env: env,
	}

	var opts []option.RequestOption
	if cmd.Root().Bool("debug") {
		opts = append(opts, debugMiddlewareOption)
	}

	format := cmd.Root().String("format")
	transform := cmd.Root().String("transform")

	if format != "auto" {
		var res []byte
		opts = append(opts, option.WithResponseBodyInto(&res))
		_, err := client.Instances.Update(ctx, instanceID, params, opts...)
		if err != nil {
			return err
		}
		obj := gjson.ParseBytes(res)
		return ShowJSON(os.Stdout, "instance update egress-credentials", obj, format, transform)
	}

	instance, err := client.Instances.Update(ctx, instanceID, params, opts...)
	if err != nil {
		return err
	}
	fmt.Println(instance.ID)
	return nil
}
