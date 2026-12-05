package main

import (
	"fmt"
	"os"

	"github.com/example/onionshop/internal/server"
)

func main() {
	fmt.Printf("add_header Cross-Origin-Opener-Policy \"same-origin\" always;\n")
	fmt.Printf("add_header Cross-Origin-Embedder-Policy \"require-corp\" always;\n")
	fmt.Printf("add_header Permissions-Policy \"%s\" always;\n", server.PermissionsPolicy)
	fmt.Fprint(os.Stderr, server.CSP)
}
