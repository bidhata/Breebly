package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"syscall"

	"breebly/host/internal/auth"
	"breebly/host/internal/installer"
	"breebly/host/internal/jobs"
	"breebly/host/internal/logging"
	"breebly/host/internal/server"
	"breebly/host/internal/storage"
)

var version = "1.0.1"

func main() {
	// 1. Detect if invoked by browser via Native Messaging arguments:
	// Chrome passes "chrome-extension://<id>/" as os.Args[1]
	// Firefox passes "/path/to/manifest.json" and "<extension-id>" as os.Args[1] and os.Args[2]
	if isBrowserInvocation(os.Args[1:]) {
		runNativeServer()
		return
	}

	// 1b. Opened directly (double-click or a bare command in a terminal): run one-step setup.
	// Browsers always start the host with arguments or a pipe, so this never affects them.
	if len(os.Args) == 1 && stdinIsTerminal() {
		os.Exit(runSetup())
	}

	// 2. Parse standard CLI flags
	setupFlag := flag.Bool("setup", false, "Copy the companion into your user folder and register it")
	installFlag := flag.Bool("install", false, "Register Native Messaging host manifests and registry keys")
	uninstallFlag := flag.Bool("uninstall", false, "Unregister and remove Native Messaging host manifests")
	diagFlag := flag.Bool("diagnostic", false, "Run diagnostic checks for Native Messaging registration")
	versionFlag := flag.Bool("version", false, "Print version and exit")
	chromeID := flag.String("chrome-id", "", "Chrome extension ID(s), comma-separated; the pinned Breebly ID is always allowed")
	firefoxID := flag.String("firefox-id", installer.DefaultFirefoxID, "Firefox extension ID")

	flag.Parse()

	if *versionFlag {
		fmt.Printf("breebly-companion version %s\n", version)
		return
	}

	if *setupFlag {
		os.Exit(runSetup())
	}

	if *installFlag {
		opts := installer.InstallOptions{
			ChromeID:  *chromeID,
			FirefoxID: *firefoxID,
		}
		if err := installer.Install(opts); err != nil {
			fmt.Fprintf(os.Stderr, "Installation failed: %v\n", err)
			os.Exit(1)
		}
		fmt.Println("Successfully installed and registered Native Messaging host:")
		fmt.Printf("  Host Name:  %s\n", installer.HostName)
		if *chromeID != "" {
			fmt.Printf("  Chrome ID:  %s\n", *chromeID)
		} else {
			fmt.Println("  Chrome ID:  (the pinned Breebly ID, plus any previously registered)")
		}
		fmt.Printf("  Firefox ID: %s\n", *firefoxID)
		return
	}

	if *uninstallFlag {
		opts := installer.UninstallOptions{}
		if err := installer.Uninstall(opts); err != nil {
			fmt.Fprintf(os.Stderr, "Uninstallation failed: %v\n", err)
			os.Exit(1)
		}
		fmt.Println("Successfully uninstalled and removed Native Messaging host registration.")
		return
	}

	if *diagFlag {
		opts := installer.DiagnosticOptions{
			ChromeID:  *chromeID,
			FirefoxID: *firefoxID,
		}
		report := installer.RunDiagnostics(opts)
		data, _ := json.MarshalIndent(report, "", "  ")
		fmt.Println(string(data))
		if !report.OverallOK {
			os.Exit(1)
		}
		return
	}

	// If no flags passed and stdin is a pipe or invoked directly, start server
	runNativeServer()
}

// stdinIsTerminal reports whether stdin is an interactive console rather than a pipe or file.
func stdinIsTerminal() bool {
	info, err := os.Stdin.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

// runSetup installs the companion for the current user and tells them what to do next.
// It returns the process exit code.
func runSetup() int {
	fmt.Println("Breebly desktop companion")
	fmt.Println("-------------------------")
	fmt.Println("Setting things up...")
	fmt.Println()

	res, err := installer.Setup(installer.InstallOptions{})
	if err != nil {
		fmt.Printf("Sorry, setup did not finish.\n  %v\n\n", err)
		fmt.Println("Close any open Breebly windows and try again. If it keeps happening,")
		fmt.Println("run this program again from a terminal with --diagnostic for details.")
		pauseBeforeExit()
		return 1
	}

	fmt.Println("[ok] Companion installed to:")
	fmt.Printf("     %s\n", res.InstalledPath)
	fmt.Println("[ok] Registered for supported browsers (Chrome, Chromium, Edge and Firefox)")
	fmt.Println()
	fmt.Println("Next steps:")
	fmt.Println("  1. Restart your browser.")
	fmt.Println("  2. Open Breebly from the toolbar and press \"Check again\".")
	fmt.Println()
	fmt.Println("You can delete the file you just opened. Breebly keeps its own copy.")
	pauseBeforeExit()
	return 0
}

// pauseBeforeExit keeps a double-clicked Windows console open long enough to read it.
func pauseBeforeExit() {
	if runtime.GOOS != "windows" {
		return
	}
	fmt.Print("\nPress Enter to close this window...")
	_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
}

func isBrowserInvocation(args []string) bool {
	if len(args) == 0 {
		return false
	}
	first := args[0]
	// Chrome: chrome-extension://<id>/
	if strings.HasPrefix(first, "chrome-extension://") {
		return true
	}
	// Firefox: path to manifest json
	if strings.HasSuffix(first, ".json") {
		return true
	}
	// Chromium or Edge flags
	if strings.HasPrefix(first, "--parent-window=") {
		return true
	}
	return false
}

func runNativeServer() {
	// Initialize file logger (never write logs to stdout)
	logger, err := logging.NewFileLogger("", logging.LevelInfo)
	if err != nil {
		// As a last resort, fallback to a null sink or stderr (never stdout!)
		logger = logging.NewLogger(os.Stderr, logging.LevelInfo)
	}
	defer logger.Close()

	// Clean any stale temp cookie files from previous interrupted sessions
	cookieMgr := auth.NewTempCookieManager(logger)
	if cleaned := cookieMgr.CleanStaleTempFiles(); cleaned > 0 {
		logger.Info("main", "Cleaned %d stale temporary cookie file(s) on startup", cleaned)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Handle OS signals for graceful shutdown
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	go func() {
		sig := <-sigCh
		logger.Info("main", "Received termination signal %v, shutting down...", sig)
		cancel()
	}()

	// Initialize persistent state store
	store, err := storage.NewStateStore("", 50)
	if err != nil {
		logger.Warn("main", "Failed to initialize state store: %v", err)
	}

	jobMgr := jobs.NewManager(store)
	srv := server.NewServer(os.Stdin, os.Stdout, logger, jobMgr)
	if err := srv.Run(ctx); err != nil {
		logger.Error("main", "Server stopped with error: %v", err)
	}
}
