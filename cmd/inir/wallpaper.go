package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/snowarch/inir-cli/internal/doctor"
	"github.com/snowarch/inir-cli/internal/wallpaper"
)

const wallpaperUsage = "Usage: inir wallpaper random <konachan|osu>"

func runWallpaper(args []string) int {
	if len(args) == 1 && (args[0] == "-h" || args[0] == "--help") {
		fmt.Println(wallpaperUsage)
		return 0
	}
	if len(args) != 2 || args[0] != "random" {
		fmt.Fprintln(os.Stderr, wallpaperUsage)
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	path, err := wallpaper.Random(ctx, doctor.NewEnv(), args[1])
	if err != nil {
		fmt.Fprintln(os.Stderr, "inir wallpaper random:", err)
		return 1
	}
	fmt.Printf("Wallpaper set: %s\n", path)
	return 0
}
