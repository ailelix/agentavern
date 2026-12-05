package main

import (
	"os"

	"github.com/ailelix/AgenTavern/cmd"
)

func main() {
	if err := cmd.Execute(); err != nil {
		os.Exit(1)
	}
}
