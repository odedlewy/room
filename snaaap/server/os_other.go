//go:build !windows

package main

import (
	"log"
	"os/exec"
)

func openBrowser(url string) { _ = exec.Command("xdg-open", url).Start() }

func alert(title, text string) { log.Println(title + ": " + text) }
