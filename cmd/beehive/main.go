package main

import (
	"github.com/csmoke66/beehive/internal/cli"
	"os"
)

func main() { os.Exit(cli.Main(os.Args[1:])) }
