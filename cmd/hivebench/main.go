package main

import (
	"context"
	"flag"
	"fmt"
	"os"

	"github.com/llsforset/HiveStrike/bench"
)

func main() {
	targets := flag.String("targets", "bench/targets", "directory of the seven offline track fixtures")
	catalog := flag.String("catalog", "arsenal/catalog.yaml", "exact-match arsenal catalog")
	flag.Parse()
	report, err := bench.AblationReport(context.Background(), *targets, *catalog)
	if err != nil {
		fmt.Fprintf(os.Stderr, "hivebench: %v\n", err)
		os.Exit(1)
	}
	fmt.Print(report)
}
