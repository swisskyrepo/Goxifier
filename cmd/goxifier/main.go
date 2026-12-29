// Command goxifier routes selected Windows applications through a SOCKS5,
// SOCKS4 or HTTPS proxy without configuring the applications themselves.
package main

import (
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"goxifier/internal/config"
	"goxifier/internal/engine"
	"goxifier/internal/logx"
	"goxifier/internal/setup"
	"goxifier/internal/ui"
	"goxifier/internal/winsys"
)

func main() {
	var (
		configPath  = flag.String("config", "", "path to the configuration file (defaults to config.toml beside the executable)")
		profile     = flag.String("profile", "", "profile to activate on startup")
		headless    = flag.Bool("console", false, "run without the window, starting the engine immediately")
		installOnly = flag.Bool("install-windivert", false, "download and install the WinDivert driver, then exit")
		noElevate   = flag.Bool("no-elevate", false, "do not relaunch with administrator rights")
		logFile     = flag.String("log", "", "append engine events to this file")
	)
	flag.Parse()

	lg := logx.New(5000)
	if *logFile != "" {
		closeLog, err := logx.TeeToFile(lg, *logFile)
		if err != nil {
			fmt.Fprintln(os.Stderr, "warning:", err)
		} else {
			defer func() { _ = closeLog.Close() }()
		}
	}

	if *installOnly {
		if err := setup.Install(exeDir(), func(m string) { fmt.Println(m) }); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			os.Exit(1)
		}
		fmt.Println("WinDivert", setup.Version, "installed in", exeDir())
		return
	}

	// WinDivert loads a kernel driver, which requires administrator rights.
	// Relaunching keeps the user from hitting a confusing failure later.
	if !winsys.IsElevated() && !*noElevate {
		args := append([]string{"-no-elevate"}, os.Args[1:]...)
		if err := winsys.RelaunchElevated(args...); err != nil {
			fmt.Fprintln(os.Stderr, "Goxifier needs administrator rights to load the WinDivert driver.")
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}

	cfg, err := config.Load(*configPath)
	if err != nil {
		fatal(lg, *headless, "Could not load the configuration", err)
		return
	}
	if *profile != "" {
		if cfg.FindProfile(*profile) == nil {
			fatal(lg, *headless, "Unknown profile",
				fmt.Errorf("%q is not one of: %s", *profile, strings.Join(cfg.ProfileNames(), ", ")))
			return
		}
		cfg.ActiveProfile = *profile
	}

	eng := engine.New(lg)
	eng.Apply(cfg)

	if *headless {
		runHeadless(cfg, eng, lg)
		return
	}

	if err := ui.Run(cfg, eng, lg); err != nil {
		fatal(lg, false, "Could not open the Goxifier window", err)
	}
	eng.Stop()
}

// runHeadless starts the engine and keeps it going until interrupted, for use
// as a background service or from a script.
func runHeadless(cfg *config.Config, eng *engine.Engine, lg *logx.Log) {
	attachConsole()
	lg.Subscribe(func(r logx.Record) { fmt.Println(r.Line()) })

	if !setup.Installed(exeDir()) {
		lg.Infof("WinDivert is missing; downloading it now.")
		if err := setup.Install(exeDir(), func(m string) { lg.Infof("%s", m) }); err != nil {
			lg.Errorf("WinDivert installation failed: %v", err)
			os.Exit(1)
		}
	}

	if err := eng.Start(cfg); err != nil {
		lg.Errorf("could not start the engine: %v", err)
		os.Exit(1)
	}

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	<-sig
	fmt.Println("Stopping...")

	done := make(chan struct{})
	go func() { eng.Stop(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		fmt.Fprintln(os.Stderr, "the engine did not stop cleanly within 10 seconds")
	}
}

func exeDir() string {
	exe, err := os.Executable()
	if err != nil {
		wd, _ := os.Getwd()
		return wd
	}
	return filepath.Dir(exe)
}

// fatal reports a startup failure everywhere it could plausibly be seen. The
// binary is linked for the GUI subsystem, so writing to stderr alone would be
// silent: a console has to be attached first, and the message also goes to the
// log file when one was requested.
func fatal(lg *logx.Log, headless bool, title string, err error) {
	if lg != nil {
		lg.Errorf("%s: %v", title, err)
	}
	if headless {
		attachConsole()
		fmt.Fprintln(os.Stderr, title+":", err)
	} else {
		showError(title, err.Error())
	}
	os.Exit(1)
}
