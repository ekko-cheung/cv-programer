//go:build vivahead

package main

import (
	"os"

	_ "github.com/vivaui/viva/headless/auto"
)

func init() { headless = os.Getenv("VIVA_HEADLESS") == "1" }
