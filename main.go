package main

import (
	"embed"
	"log"
	"os"
	"runtime"

	"github.com/vivaui/viva/app"

	"github.com/ekko-cheung/cv-programer/internal/desktop"
)

//go:embed assets/icon.png assets/tray.png
var assets embed.FS

var headless bool

// Tagged release builds set these in release_build.go.
var buildVersion, updatePublicKey string

func init() { runtime.LockOSThread() }

func main() {
	icon, _ := assets.ReadFile("assets/icon.png")
	tray, _ := assets.ReadFile("assets/tray.png")
	if err := desktop.Run(icon, tray, headless, buildVersion, updatePublicKey); err != nil {
		log.Print(err)
		if !headless {
			app.ShowFatalError("CV Programer", err.Error())
		}
		os.Exit(1)
	}
}
