package torblock

import (
	"log"
	"os"
)

// Traefik logs what a plugin writes to stdout at DEBUG level and what it
// writes to stderr at ERROR level.
var (
	logInfo  = log.New(os.Stdout, "torblock: ", 0)
	logError = log.New(os.Stderr, "torblock: ", 0)
)
