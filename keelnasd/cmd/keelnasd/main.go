// keelnasd is keelNAS's management daemon and, invoked as keelnas (or keelnasd COMMAND),
// its command line. docs/04-keelnasd.md is the specification.
package main

import (
	"fmt"
	"log"
	"os"
	"path/filepath"

	"keelnas/internal/cli"
	"keelnas/internal/nas"
	"keelnas/internal/sys"
	"keelnas/pkg/disktest"
)

var version = "dev"

func main() {
	args := os.Args[1:]
	if filepath.Base(os.Args[0]) != "keelnas" {
		switch {
		case len(args) > 0 && args[0] == "serve":
			serve()
			return
		case len(args) > 0 && args[0] == "_burnin": // a burn-in's I/O, started by keelnasd serve (pkg/disktest)
			if err := disktest.BurnInChild(os.Stdin, os.Stdout); err != nil {
				fmt.Fprintln(os.Stderr, "keelnasd _burnin:", err)
				os.Exit(1)
			}
			return
		case len(args) > 0 && args[0] == "_access": // what an account may do, as that account (docs/16), started by keelnasd serve
			if err := nas.AccessChild(os.Stdin, os.Stdout); err != nil {
				fmt.Fprintln(os.Stderr, "keelnasd _access:", err)
				os.Exit(1)
			}
			return
		case len(args) > 0 && args[0] == "version":
			fmt.Println("keelnasd", version)
			return
		case len(args) == 0:
			fmt.Fprintln(os.Stderr, "usage: keelnasd serve | version | COMMAND (see keelnas help)")
			os.Exit(2)
		}
	}
	os.Exit(cli.New(nas.Socket).Run(args))
}

func serve() {
	lg := log.New(os.Stdout, "", log.LstdFlags)
	srv, err := nas.NewServer(sys.Real{}, nas.StatePath, version, lg)
	if err != nil {
		lg.Fatalf("keelnasd: %v", err)
	}
	srv.SetViewCache(filepath.Join(filepath.Dir(nas.StatePath), "view-cache"))
	lg.Fatalf("keelnasd: %v", srv.Serve(nas.Socket))
}
