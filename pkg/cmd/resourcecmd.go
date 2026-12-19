package cmd

import (
	"context"
	"fmt"
	"math"
	"os"
	"strings"

	"github.com/c2h5oh/datasize"
	"github.com/kernel/hypeman-go"
	"github.com/kernel/hypeman-go/option"
	"github.com/tidwall/gjson"
	"github.com/urfave/cli/v3"
)

var resourcesCmd = cli.Command{
	Name:    "resources",
	Aliases: []string{"resource"},
	Usage:   "Show server resource capacity and allocation status",
	Description: `Display current host resource capacity, allocation status, and per-instance breakdown.

Resources include CPU, memory, disk, network, and GPU (if available).
Oversubscription ratios are applied to calculate effective limits. GPU profile
availability counts how many more instances can be placed if only that profile
is added. Counts aren't additive: placing one profile can reduce the capacity
for other profiles on the same GPU.

Allocatable GPU slots are free slots eligible for placement. For vGPU, this
excludes VFs quarantined after a guest driver initialization failure. A VF can
count as both used and quarantined until the instance releases it. If the VF
health state cannot be read or written, no vGPU slots are allocatable until the
state is repaired or the next write succeeds.

Examples:
  # Show all resources (default table format)
  hypeman resources

  # Show resources as JSON
  hypeman resources --format json

  # Show only GPU information
  hypeman resources --transform gpu`,
	Commands: []*cli.Command{
		&resourcesReclaimMemoryCmd,
	},
	// urfave/cli falls back to the no-subcommand help template when a command has
	// exactly one subcommand and the help command is hidden, which would drop
	// reclaim-memory from `hypeman resources --help`.
	CustomHelpTemplate: cli.SubcommandHelpTemplate,
	Action:             handleResources,
	HideHelpCommand:    true,
}

var resourcesReclaimMemoryCmd = cli.Command{
	Name:  "reclaim-memory",
	Usage: "Request guest memory reclaim from reclaim-eligible instances",
	Description: `Request guest memory reclaim across eligible instances.

Examples:
  hypeman resources reclaim-memory --reclaim-bytes 512MB --dry-run
  hypeman resources reclaim-memory --reclaim-bytes 1073741824 --hold-for 10m --reason "pack host before launch"`,
	Flags: []cli.Flag{
		&cli.StringFlag{
			Name:     "reclaim-bytes",
			Usage:    `Total guest memory to reclaim (e.g., "512MB", "2GB", or "1048576" for raw bytes)`,
			Required: true,
		},
		&cli.BoolFlag{
			Name:  "dry-run",
			Usage: "Compute reclaim plan without applying balloon changes",
		},
		&cli.StringFlag{
			Name:  "hold-for",
			Usage: `Duration to keep reclaim hold active (e.g., "5m", "30s")`,
		},
		&cli.StringFlag{
			Name:  "reason",
			Usage: "Operator-provided reason attached to logs and traces",
		},
	},
	Action:          handleResourcesReclaimMemory,
	HideHelpCommand: true,
}

func handleResources(ctx context.Context, cmd *cli.Command) error {
	client := hypeman.NewClient(getDefaultRequestOptions(cmd)...)

	var opts []option.RequestOption
	if cmd.Root().Bool("debug") {
		opts = append(opts, debugMiddlewareOption)
	}

	var res []byte
	opts = append(opts, option.WithResponseBodyInto(&res))
	_, err := client.Resources.Get(ctx, opts...)
	if err != nil {
		return err
	}

	format := cmd.Root().String("format")
	transform := cmd.Root().String("transform")

	// If format is "auto", use our custom table format
	if format == "auto" || format == "" {
		return showResourcesTable(res)
	}

	// Otherwise use standard JSON display
	obj := gjson.ParseBytes(res)
	return ShowJSON(os.Stdout, "resources", obj, format, transform)
}

func handleResourcesReclaimMemory(ctx context.Context, cmd *cli.Command) error {
	client := hypeman.NewClient(getDefaultRequestOptions(cmd)...)

	reclaimBytes, err := parseReclaimBytes(cmd.String("reclaim-bytes"))
	if err != nil {
		return err
	}

	request := hypeman.MemoryReclaimRequestParam{
		ReclaimBytes: reclaimBytes,
	}
	if cmd.IsSet("dry-run") {
		request.DryRun = hypeman.Opt(cmd.Bool("dry-run"))
	}
	if holdFor := cmd.String("hold-for"); holdFor != "" {
		request.HoldFor = hypeman.Opt(holdFor)
	}
	if reason := cmd.String("reason"); reason != "" {
		request.Reason = hypeman.Opt(reason)
	}

	params := hypeman.ResourceReclaimMemoryParams{
		MemoryReclaimRequest: request,
	}

	var opts []option.RequestOption
	if cmd.Root().Bool("debug") {
		opts = append(opts, debugMiddlewareOption)
	}

	var res []byte
	opts = append(opts, option.WithResponseBodyInto(&res))
	_, err = client.Resources.ReclaimMemory(ctx, params, opts...)
	if err != nil {
		return err
	}

	format := cmd.Root().String("format")
	transform := cmd.Root().String("transform")
	obj := gjson.ParseBytes(res)

	if format == "auto" || format == "" {
		fmt.Printf("Requested reclaim: %d bytes\n", obj.Get("requested_reclaim_bytes").Int())
		fmt.Printf("Planned reclaim:   %d bytes\n", obj.Get("planned_reclaim_bytes").Int())
		fmt.Printf("Applied reclaim:   %d bytes\n", obj.Get("applied_reclaim_bytes").Int())
		fmt.Printf("Host pressure:     %s\n", obj.Get("host_pressure_state").String())
		fmt.Printf("Actions:           %d\n", len(obj.Get("actions").Array()))
		return nil
	}

	return ShowJSON(os.Stdout, "resources reclaim-memory", obj, format, transform)
}

func parseReclaimBytes(raw string) (int64, error) {
	if raw == "" {
		return 0, fmt.Errorf("reclaim-bytes is required")
	}

	var size datasize.ByteSize
	if err := size.UnmarshalText([]byte(raw)); err != nil {
		return 0, fmt.Errorf("invalid reclaim-bytes %q: %w", raw, err)
	}
	if size == 0 {
		return 0, fmt.Errorf("reclaim-bytes must be greater than 0")
	}
	if size.Bytes() > math.MaxInt64 {
		return 0, fmt.Errorf("reclaim-bytes %q exceeds the maximum supported size", raw)
	}

	return int64(size.Bytes()), nil
}

func showResourcesTable(data []byte) error {
	obj := gjson.ParseBytes(data)

	// Print resource summary table
	fmt.Println("RESOURCE   CAPACITY       EFFECTIVE      ALLOCATED      AVAILABLE      OVERSUB")
	fmt.Println(strings.Repeat("-", 75))

	printResourceRow("cpu", obj.Get("cpu"), "cores")
	printResourceRow("memory", obj.Get("memory"), "bytes")
	printResourceRow("disk", obj.Get("disk"), "bytes")
	printResourceRow("disk_io", obj.Get("disk_io"), "disk_bps")
	printResourceRow("network", obj.Get("network"), "bps")

	// Print GPU information if available
	gpu := obj.Get("gpu")
	if gpu.Exists() && gpu.Type != gjson.Null {
		fmt.Println()
		printGPUInfo(gpu)
	}

	// Print disk breakdown if available
	diskBreakdown := obj.Get("disk_breakdown")
	if diskBreakdown.Exists() {
		fmt.Println()
		fmt.Println("DISK BREAKDOWN:")
		if v := diskBreakdown.Get("images_bytes").Int(); v > 0 {
			fmt.Printf("  Images:     %s\n", formatBytes(v))
		}
		if v := diskBreakdown.Get("volumes_bytes").Int(); v > 0 {
			fmt.Printf("  Volumes:    %s\n", formatBytes(v))
		}
		if v := diskBreakdown.Get("overlays_bytes").Int(); v > 0 {
			fmt.Printf("  Overlays:   %s\n", formatBytes(v))
		}
		if v := diskBreakdown.Get("oci_cache_bytes").Int(); v > 0 {
			fmt.Printf("  OCI Cache:  %s\n", formatBytes(v))
		}
	}

	// Print allocations if any
	allocations := obj.Get("allocations")
	if allocations.Exists() && allocations.IsArray() && len(allocations.Array()) > 0 {
		fmt.Println()
		fmt.Println("ALLOCATIONS:")
		table := NewTableWriter(os.Stdout, "INSTANCE", "CPU", "MEMORY", "DISK", "DISK I/O", "NET DOWN", "NET UP")
		table.TruncOrder = []int{0} // Only truncate INSTANCE name if needed
		allocations.ForEach(func(key, value gjson.Result) bool {
			name := value.Get("instance_name").String()
			cpu := fmt.Sprintf("%d", value.Get("cpu").Int())
			mem := formatBytes(value.Get("memory_bytes").Int())
			disk := formatBytes(value.Get("disk_bytes").Int())
			diskIO := formatDiskBps(value.Get("disk_io_bps").Int())
			netDown := formatBps(value.Get("network_download_bps").Int())
			netUp := formatBps(value.Get("network_upload_bps").Int())
			table.AddRow(name, cpu, mem, disk, diskIO, netDown, netUp)
			return true
		})
		table.Render()
	}

	return nil
}

func printResourceRow(name string, res gjson.Result, unit string) {
	if !res.Exists() {
		return
	}

	capacity := res.Get("capacity").Int()
	effective := res.Get("effective_limit").Int()
	allocated := res.Get("allocated").Int()
	available := res.Get("available").Int()
	ratio := res.Get("oversub_ratio").Float()

	var capStr, effStr, allocStr, availStr string

	switch unit {
	case "bytes":
		capStr = formatBytes(capacity)
		effStr = formatBytes(effective)
		allocStr = formatBytes(allocated)
		availStr = formatBytes(available)
	case "bps":
		capStr = formatBps(capacity)
		effStr = formatBps(effective)
		allocStr = formatBps(allocated)
		availStr = formatBps(available)
	case "disk_bps":
		capStr = formatDiskBps(capacity)
		effStr = formatDiskBps(effective)
		allocStr = formatDiskBps(allocated)
		availStr = formatDiskBps(available)
	default:
		capStr = fmt.Sprintf("%d", capacity)
		effStr = fmt.Sprintf("%d", effective)
		allocStr = fmt.Sprintf("%d", allocated)
		availStr = fmt.Sprintf("%d", available)
	}

	ratioStr := fmt.Sprintf("%.1fx", ratio)
	if ratio == 1.0 {
		ratioStr = "1.0x"
	}

	fmt.Printf("%-10s %-14s %-14s %-14s %-14s %s\n", name, capStr, effStr, allocStr, availStr, ratioStr)
}

func printGPUInfo(gpu gjson.Result) {
	mode := gpu.Get("mode").String()
	totalSlots := gpu.Get("total_slots").Int()
	usedSlots := gpu.Get("used_slots").Int()
	fmt.Printf("GPU: %s mode (%d/%d slots used", mode, usedSlots, totalSlots)
	if slots := gpu.Get("allocatable_slots"); slots.Exists() {
		fmt.Printf(", %d allocatable", slots.Int())
	}
	if slots := gpu.Get("quarantined_slots"); mode == "vgpu" && slots.Exists() {
		fmt.Printf(", %d quarantined", slots.Int())
	}
	fmt.Println(")")

	if reason := gpu.Get("placement_disabled_reason").String(); reason != "" {
		fmt.Printf("Placement disabled: %s\n", reason)
	}

	if mode == "vgpu" {
		profiles := gpu.Get("profiles")
		if profiles.Exists() && profiles.IsArray() && len(profiles.Array()) > 0 {
			fmt.Println("PROFILE        VRAM       AVAILABLE")
			fmt.Println(strings.Repeat("-", 40))
			profiles.ForEach(func(key, value gjson.Result) bool {
				name := value.Get("name").String()
				framebufferMB := value.Get("framebuffer_mb").Int()
				available := value.Get("available").Int()
				vram := formatMB(framebufferMB)
				fmt.Printf("%-14s %-10s %d\n", name, vram, available)
				return true
			})
			fmt.Println("Availability is per profile; counts are not additive.")
		}
	} else if mode == "passthrough" {
		devices := gpu.Get("devices")
		if devices.Exists() && devices.IsArray() && len(devices.Array()) > 0 {
			fmt.Println("DEVICE                         AVAILABLE")
			fmt.Println(strings.Repeat("-", 45))
			devices.ForEach(func(key, value gjson.Result) bool {
				name := value.Get("name").String()
				available := value.Get("available").Bool()
				availStr := "no"
				if available {
					availStr = "yes"
				}
				fmt.Printf("%-30s %s\n", name, availStr)
				return true
			})
		}
	}
}

func formatBytes(b int64) string {
	const (
		KB = 1024
		MB = KB * 1024
		GB = MB * 1024
		TB = GB * 1024
	)

	switch {
	case b >= TB:
		return fmt.Sprintf("%.1f TB", float64(b)/TB)
	case b >= GB:
		return fmt.Sprintf("%.1f GB", float64(b)/GB)
	case b >= MB:
		return fmt.Sprintf("%.1f MB", float64(b)/MB)
	case b >= KB:
		return fmt.Sprintf("%.1f KB", float64(b)/KB)
	default:
		return fmt.Sprintf("%d B", b)
	}
}

func formatMB(mb int64) string {
	if mb >= 1024 {
		return fmt.Sprintf("%.1f GB", float64(mb)/1024)
	}
	return fmt.Sprintf("%d MB", mb)
}

// formatBps converts bytes per second (as returned by the API) to a human-readable
// bits per second string (Kbps, Mbps, Gbps). The API stores bandwidth in bytes/sec,
// but users specify and expect to see bandwidth in bits/sec (the standard unit for
// network bandwidth).
func formatBps(bytesPerSec int64) string {
	const (
		Kbps = 1000
		Mbps = Kbps * 1000
		Gbps = Mbps * 1000
	)

	// Convert bytes/sec to bits/sec (multiply by 8)
	bps := bytesPerSec * 8

	switch {
	case bps >= Gbps:
		return fmt.Sprintf("%.1f Gbps", float64(bps)/Gbps)
	case bps >= Mbps:
		return fmt.Sprintf("%.0f Mbps", float64(bps)/Mbps)
	case bps >= Kbps:
		return fmt.Sprintf("%.0f Kbps", float64(bps)/Kbps)
	default:
		return fmt.Sprintf("%d bps", bps)
	}
}

// formatDiskBps formats disk I/O bandwidth in bytes per second to a human-readable
// string (KB/s, MB/s, GB/s). Unlike network bandwidth which uses bits, disk I/O
// is conventionally displayed in bytes per second.
func formatDiskBps(bytesPerSec int64) string {
	const (
		KBps = 1000
		MBps = KBps * 1000
		GBps = MBps * 1000
	)

	switch {
	case bytesPerSec >= GBps:
		return fmt.Sprintf("%.1f GB/s", float64(bytesPerSec)/GBps)
	case bytesPerSec >= MBps:
		return fmt.Sprintf("%.0f MB/s", float64(bytesPerSec)/MBps)
	case bytesPerSec >= KBps:
		return fmt.Sprintf("%.0f KB/s", float64(bytesPerSec)/KBps)
	case bytesPerSec == 0:
		return "-"
	default:
		return fmt.Sprintf("%d B/s", bytesPerSec)
	}
}
