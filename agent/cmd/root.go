package cmd

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/komari-monitor/komari-agent/dnsresolver"
	"github.com/komari-monitor/komari-agent/internal/localpolicy"
	"github.com/komari-monitor/komari-agent/monitoring/netstatic"
	monitoring "github.com/komari-monitor/komari-agent/monitoring/unit"
	"github.com/komari-monitor/komari-agent/server"
	"github.com/komari-monitor/komari-agent/update"
	"github.com/spf13/cobra"

	pkg_flags "github.com/komari-monitor/komari-agent/cmd/flags"
)

var flags = pkg_flags.GlobalConfig

var warningPanelHost, warningRunAsUser string

var RootCmd = &cobra.Command{
	Use:   "pierops-agent",
	Short: "PierOps Agent",
	Long:  `PierOps Agent is based on Komari Agent.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		// Notification helpers must not load the service's config or credentials.
		if flags.ShowWarning {
			ShowToast()
			return nil
		}
		loadFromEnv() // 从环境变量加载配置，覆盖解析
		if flags.ConfigFile != "" {
			bytes, err := os.ReadFile(flags.ConfigFile)
			if err != nil {
				return fmt.Errorf("failed to read config file: %w", err)
			}
			err = json.Unmarshal(bytes, flags)
			if err != nil {
				return fmt.Errorf("failed to parse config file: %w", err)
			}
		}
		if !flags.DisableAutoUpdate {
			return fmt.Errorf("PierOps does not allow upstream auto-update; upgrade with a reviewed PierOps build")
		}
		if flags.PreferIPVersion != "" && flags.PreferIPVersion != "4" && flags.PreferIPVersion != "6" {
			return fmt.Errorf("invalid --prefer-ip-version value %q: expected 4 or 6", flags.PreferIPVersion)
		}
		if err := server.ConfigureHubTransport(); err != nil {
			return fmt.Errorf("configure Hub authentication: %w", err)
		}
		if flags.EnableFileRead || flags.EnableFileWrite || flags.EnableTerminal || flags.EnableExec || flags.EnableDockerRead || flags.EnableDockerWrite || flags.EnableNetworkRead || flags.EnableNetworkWrite || flags.EnableNetworkKeyRotate {
			if flags.NodeUUID == "" || strings.TrimSpace(flags.HubPublicKey) == "" {
				return fmt.Errorf("operational capabilities require --node-uuid and --hub-public-key")
			}
		}
		if strings.TrimSpace(flags.HubPublicKey) != "" {
			if err := server.ConfigureHubPublicKey(flags.HubPublicKey); err != nil {
				return fmt.Errorf("invalid --hub-public-key: %w", err)
			}
		}
		server.ConfigureDocker(flags.DockerSocket)
		if flags.EnableFileRead || flags.EnableFileWrite {
			if strings.TrimSpace(flags.FileRoots) == "" {
				return fmt.Errorf("file capabilities require --file-roots")
			}
		}
		if err := server.ValidateIdentityFileRoots(splitFileRoots(flags.FileRoots)); err != nil {
			return err
		}
		if err := server.ConfigureFileRoots(splitFileRoots(flags.FileRoots)); err != nil {
			return err
		}
		if flags.EnableTerminal {
			if _, err := localpolicy.TerminalShell(flags.ExecutionUser); err != nil {
				return err
			}
		} else if flags.EnableExec {
			if err := localpolicy.ValidateExecutionUser(flags.ExecutionUser); err != nil {
				return err
			}
		}
		// 捕获中止信号，优雅退出
		stopCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()

		if flags.CustomDNS != "" {
			dnsresolver.SetCustomDNSServer(flags.CustomDNS)
		}
		confirmContext, cancelConfirmation := context.WithTimeout(stopCtx, 30*time.Second)
		confirmationErr := server.ConfirmHubIdentity(confirmContext)
		cancelConfirmation()
		if confirmationErr != nil {
			return fmt.Errorf("confirm machine identity: %w", confirmationErr)
		}
		stopProvisioning, err := server.StartProvisioning(stopCtx)
		if err != nil {
			return fmt.Errorf("configure secure provisioning: %w", err)
		}
		defer stopProvisioning()
		go server.RunIdentityRenewal(stopCtx, func(err error) { log.Print(err) })
		stopWarning := startSecurityWarning(stopCtx)
		defer stopWarning()
		shutdown := newShutdownCoordinator(func() { stop(); stopProvisioning(); server.CloseHubTransport(); stopWarning() }, netstatic.Stop, os.Exit)
		go func() {
			<-stopCtx.Done()
			log.Printf("shutting down gracefully...")
			shutdown.shutdown(0)
		}()

		if flags.MonthRotate != 0 {
			err := netstatic.StartOrContinue()
			if err != nil {
				log.Println("Failed to start netstatic monitoring:", err)
			}
			nics, err := monitoring.InterfaceList()
			if err != nil {
				log.Println("Failed to get interface list for netstatic:", err)
			}
			err = netstatic.SetNewConfig(netstatic.NetStaticConfig{
				Nics: nics,
			})
			if err != nil {
				log.Println("Failed to set netstatic config:", err)
			}
		}

		log.Println("PierOps Agent", update.CurrentVersion)
		log.Println("Upstream Repo:", update.Repo)

		// 设置 DNS 解析行为
		if flags.CustomDNS != "" {
			dnsresolver.SetCustomDNSServer(flags.CustomDNS)
			log.Printf("Using custom DNS server: %s", flags.CustomDNS)
		} else {
			// 未设置则使用系统默认 DNS（不使用内置列表）
			log.Printf("Using system default DNS resolver")
		}

		// Auto discovery
		if flags.AutoDiscoveryKey != "" {
			err := handleAutoDiscovery()
			if err != nil {
				return fmt.Errorf("auto-discovery failed: %w", err)
			}
		}
		if err := pkg_flags.CaptureStartupConfig(map[string]interface{}{
			"warning_panel_host":  warningPanelHost,
			"warning_run_as_user": warningRunAsUser,
		}); err != nil {
			return fmt.Errorf("failed to capture startup configuration: %w", err)
		}
		diskList, err := monitoring.DiskList()
		if err != nil {
			log.Println("Failed to get disk list:", err)
		}
		log.Println("Monitoring Mountpoints:", diskList)
		interfaceList, err := monitoring.InterfaceList()
		if err != nil {
			log.Println("Failed to get interface list:", err)
		}
		log.Println("Monitoring Interfaces:", interfaceList)

		// 忽略不安全的证书
		if flags.IgnoreUnsafeCert {
			http.DefaultTransport.(*http.Transport).TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
		}
		// 自动更新：后台立即检查一次并按周期复查，避免启动被 GitHub 访问阻塞
		if !flags.DisableAutoUpdate {
			go update.DoUpdateWorks(func() {
				shutdown.shutdown(42)
			})
		}
		go server.DoUploadBasicInfoWorks()
		for {
			server.UpdateBasicInfo()
			server.EstablishWebSocketConnection(func() {
				shutdown.shutdown(42)
			})
		}
	},
}

func Execute() {
	for i, arg := range os.Args {
		if arg == "-autoUpdate" || arg == "--autoUpdate" {
			log.Println("WARNING: The -autoUpdate flag is deprecated in version 0.0.9 and later. Use --disable-auto-update to configure auto-update behavior.")
			// 从参数列表中移除该参数，防止cobra解析错误
			os.Args = append(os.Args[:i], os.Args[i+1:]...)
			break
		}
		if arg == "-memory-mode-available" || arg == "--memory-mode-available" {
			//flags.MemoryIncludeCache = true
			log.Println("WARNING: The --memory-mode-available flag is deprecated in version 1.0.70 and later. Use --memory-include-cache to report memory usage including cache/buffer.")
			os.Args = append(os.Args[:i], os.Args[i+1:]...)
		}
	}

	if err := RootCmd.Execute(); err != nil {
		log.Println(err)
		os.Exit(1)
	}
}

func init() {
	RootCmd.PersistentFlags().StringVar(&flags.ProvisioningManifest, "provisioning-manifest", "", "Protected optional secure provisioning manifest")
	RootCmd.PersistentFlags().StringVar(&flags.AuthMode, "auth-mode", "legacy", "Hub authentication: legacy or mtls (no automatic fallback)")
	RootCmd.PersistentFlags().StringVar(&flags.IdentityDir, "identity-dir", "/var/lib/pierops-agent/identity", "Private directory of enrolled identity generations")
	RootCmd.PersistentFlags().StringVar(&flags.ServerCACert, "server-ca-cert", "", "Optional separate Hub HTTPS Server CA file for mTLS")
	RootCmd.PersistentFlags().StringVarP(&flags.Token, "token", "t", "", "API token")
	//RootCmd.MarkPersistentFlagRequired("token")
	RootCmd.PersistentFlags().StringVarP(&flags.Endpoint, "endpoint", "e", "", "API endpoint")
	//RootCmd.MarkPersistentFlagRequired("endpoint")
	RootCmd.PersistentFlags().StringVar(&flags.AutoDiscoveryKey, "auto-discovery", "", "Auto discovery key for the agent")
	RootCmd.PersistentFlags().BoolVar(&flags.DisableAutoUpdate, "disable-auto-update", true, "Disable upstream automatic updates")
	RootCmd.PersistentFlags().BoolVar(&flags.EnableFileRead, "enable-file-read", false, "Allow remote reads inside configured roots")
	RootCmd.PersistentFlags().BoolVar(&flags.EnableFileWrite, "enable-file-write", false, "Allow remote writes inside configured roots")
	RootCmd.PersistentFlags().BoolVar(&flags.EnableTerminal, "enable-terminal", false, "Allow remote terminal as execution-user")
	RootCmd.PersistentFlags().BoolVar(&flags.EnableExec, "enable-exec", false, "Allow remote commands as execution-user")
	RootCmd.PersistentFlags().BoolVar(&flags.EnableDockerRead, "enable-docker-read", false, "Allow read-only Docker Engine inspection via local socket")
	RootCmd.PersistentFlags().BoolVar(&flags.EnableDockerWrite, "enable-docker-write", false, "Allow controlled Docker container start/stop/restart via local socket")
	RootCmd.PersistentFlags().BoolVar(&flags.EnableNetworkRead, "enable-network-read", false, "Allow read-only WireGuard interface discovery (no writes, no private keys)")
	RootCmd.PersistentFlags().BoolVar(&flags.EnableNetworkWrite, "enable-network-write", false, "Allow forwarding signed Fabric write operations to local pierops-net-helper (default false)")
	RootCmd.PersistentFlags().BoolVar(&flags.EnableNetworkKeyRotate, "enable-network-key-rotate", false, "Allow forwarding signed Fabric WireGuard key rotation requests to local pierops-net-helper (default false)")
	RootCmd.PersistentFlags().StringVar(&flags.FabricHelperSocket, "fabric-helper-socket", "/run/pierops/net-helper.sock", "Local pierops-net-helper Unix domain socket path")
	RootCmd.PersistentFlags().StringVar(&flags.DockerSocket, "docker-socket", "/var/run/docker.sock", "Local Docker Engine Unix socket path")
	RootCmd.PersistentFlags().StringVar(&flags.FileRoots, "file-roots", "", "Semicolon-separated allowed absolute directories")
	RootCmd.PersistentFlags().StringVar(&flags.ExecutionUser, "execution-user", "", "Non-root local user for commands and terminals")
	RootCmd.PersistentFlags().StringVar(&flags.NodeUUID, "node-uuid", "", "Hub node UUID bound to operation tickets")
	RootCmd.PersistentFlags().StringVar(&flags.HubPublicKey, "hub-public-key", "", "Pinned Hub Ed25519 public key for operation tickets (ed25519:...)")
	RootCmd.PersistentFlags().BoolVar(&flags.DisableWebSsh, "disable-web-ssh", false, "Disable remote control(web ssh and rce)")
	//RootCmd.PersistentFlags().BoolVar(&flags.MemoryModeAvailable, "memory-mode-available", false, "[deprecated]Report memory as available instead of used.")
	RootCmd.PersistentFlags().Float64VarP(&flags.Interval, "interval", "i", 3.0, "Interval in seconds")
	RootCmd.PersistentFlags().BoolVarP(&flags.IgnoreUnsafeCert, "ignore-unsafe-cert", "u", false, "Ignore unsafe certificate errors")
	RootCmd.PersistentFlags().IntVarP(&flags.MaxRetries, "max-retries", "r", 3, "Maximum number of retries")
	RootCmd.PersistentFlags().IntVarP(&flags.ReconnectInterval, "reconnect-interval", "c", 5, "Reconnect interval in seconds")
	RootCmd.PersistentFlags().IntVar(&flags.InfoReportInterval, "info-report-interval", 5, "Interval in minutes for reporting basic info")
	RootCmd.PersistentFlags().StringVar(&flags.IncludeNics, "include-nics", "", "Comma-separated list of network interfaces to include")
	RootCmd.PersistentFlags().StringVar(&flags.ExcludeNics, "exclude-nics", "", "Comma-separated list of network interfaces to exclude")
	RootCmd.PersistentFlags().StringVar(&flags.IncludeMountpoints, "include-mountpoint", "", "Semicolon-separated list of mount points to include for disk statistics")
	RootCmd.PersistentFlags().IntVar(&flags.MonthRotate, "month-rotate", 0, "Month reset for network statistics (0 to disable)")
	RootCmd.PersistentFlags().BoolVar(&flags.MemoryIncludeCache, "memory-include-cache", false, "Include cache/buffer in memory usage")
	RootCmd.PersistentFlags().BoolVar(&flags.MemoryReportRawUsed, "memory-exclude-bcf", false, "Use \"raminfo.Used = v.Total - v.Free - v.Buffers - v.Cached\" calculation for memory usage")
	RootCmd.PersistentFlags().StringVar(&flags.CustomDNS, "custom-dns", "", "Custom DNS server to use (e.g. 8.8.8.8, 114.114.114.114). By default, the program uses the system DNS resolver.")
	RootCmd.PersistentFlags().BoolVar(&flags.EnableGPU, "gpu", false, "Enable detailed GPU monitoring (usage, memory, multi-GPU support)")
	RootCmd.PersistentFlags().BoolVar(&flags.ShowWarning, "show-warning", false, "Show security warning on Windows, run once as a subprocess")
	RootCmd.PersistentFlags().StringVar(&warningPanelHost, "warning-panel-host", "", "Panel host shown by the notification helper")
	RootCmd.PersistentFlags().StringVar(&warningRunAsUser, "warning-run-as-user", "", "Agent account shown by the notification helper")
	_ = RootCmd.PersistentFlags().MarkHidden("warning-panel-host")
	_ = RootCmd.PersistentFlags().MarkHidden("warning-run-as-user")
	RootCmd.PersistentFlags().StringVar(&flags.CustomIpv4, "custom-ipv4", "", "Custom IPv4 address to use")
	RootCmd.PersistentFlags().StringVar(&flags.CustomIpv6, "custom-ipv6", "", "Custom IPv6 address to use")
	RootCmd.PersistentFlags().BoolVar(&flags.GetIpAddrFromNic, "get-ip-addr-from-nic", false, "Get IP address from network interface")
	RootCmd.PersistentFlags().StringVar(&flags.ConfigFile, "config", "", "Path to the configuration file")
	RootCmd.PersistentFlags().BoolVar(&flags.DisableCompression, "disable-compression", false, "Disable v2 gzip/permessage-deflate compression")
	RootCmd.PersistentFlags().StringVar(&flags.PreferIPVersion, "prefer-ip-version", "", "Prefer IP version for dashboard connections: 4 or 6")
	RootCmd.PersistentFlags().ParseErrorsWhitelist.UnknownFlags = true
}

func loadFromEnv() {
	val := reflect.ValueOf(flags).Elem()
	typ := val.Type()

	for i := 0; i < val.NumField(); i++ {
		field := val.Field(i)
		fieldType := typ.Field(i)

		// Get the env tag
		envTag := fieldType.Tag.Get("env")
		if envTag == "" {
			continue
		}

		// Get the environment variable value
		envValue := os.Getenv(envTag)
		if envValue == "" {
			continue
		}

		// Set the field based on its type
		switch field.Kind() {
		case reflect.String:
			field.SetString(envValue)
		case reflect.Bool:
			if value, err := strconv.ParseBool(envValue); err == nil {
				field.SetBool(value)
			}
		case reflect.Int:
			if intVal, err := strconv.Atoi(envValue); err == nil {
				field.SetInt(int64(intVal))
			}
		case reflect.Float64:
			if floatVal, err := strconv.ParseFloat(envValue, 64); err == nil {
				field.SetFloat(floatVal)
			}
		}
	}
}

func splitFileRoots(value string) []string {
	var roots []string
	for _, root := range strings.Split(value, ";") {
		if root = strings.TrimSpace(root); root != "" {
			roots = append(roots, root)
		}
	}
	return roots
}
