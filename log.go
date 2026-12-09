package torblock

import (
	"log"
	"os"
)

// Traefik logs what a plugin writes to stderr at ERROR level, and stdout at
// a lower level: keep normal activity (updates, denied requests) on stdout.
var (
	logInfo  = log.New(os.Stdout, "torblock: ", 0)
	logError = log.New(os.Stderr, "torblock: ", 0)
)
