package main

import (
	"bufio"
	"context"
	"fmt"
	"net/http"
	"os"
	"runtime"
	"strings"
	"time"

	"kula/internal/updater"
)

func runUpdate(checkOnly, assumeYes bool) int {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	client := &http.Client{Timeout: 30 * time.Second}
	info, err := updater.Check(ctx, client, updater.DefaultLatestReleaseURL, version, runtime.GOARCH)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error checking for updates: %v\n", err)
		return 1
	}

	fmt.Printf("Current version: %s\n", info.CurrentVersion)
	fmt.Printf("Latest version:  %s\n", info.LatestVersion)

	if !info.UpdateAvailable {
		fmt.Println("You are up-to-date!")
		return 0
	}

	if checkOnly {
		fmt.Printf("Update available: %s\n", info.ReleaseURL)
		return 0
	}

	execPath, err := os.Executable()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error locating kula binary: %v\n", err)
		return 1
	}
	if reason := updater.DetectManagedInstall(execPath); reason != "" {
		fmt.Fprintf(os.Stderr, "Cannot self-update: %s\n", reason)
		return 1
	}

	if !assumeYes {
		fmt.Printf("Update %s -> %s (%s)? [y/N] ", info.CurrentVersion, info.LatestVersion, info.AssetName)
		reader := bufio.NewReader(os.Stdin)
		reply, _ := reader.ReadString('\n')
		reply = strings.TrimSpace(strings.ToLower(reply))
		if reply != "y" && reply != "yes" {
			fmt.Println("Update cancelled.")
			return 0
		}
	}

	fmt.Printf("Downloading and verifying %s...\n", info.AssetName)
	if err := updater.Apply(ctx, client, info, execPath); err != nil {
		fmt.Fprintf(os.Stderr, "Update failed: %v\n", err)
		return 1
	}
	fmt.Printf("Updated to %s. Restart the kula service to run the new version.\n", info.LatestVersion)
	return 0
}
