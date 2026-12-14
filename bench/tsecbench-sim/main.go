package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/llsforset/HiveStrike/internal/testbed"
)

func main() {
	listen := flag.String("listen", "127.0.0.1:19443", "where the stand-in listens")
	token := flag.String("token", "local-rehearsal", "the token the stand-in answers to")
	second := flag.String("second", "", "challenge ids that get a second flag nobody finds (comma-separated)")
	quiet := flag.Bool("quiet", false, "print nothing but the listening line")
	flag.Parse()
	if flag.NArg() > 0 {
		fmt.Fprintln(os.Stderr, "usage: tsecbench-sim [-listen addr] [-token t] [-second ids] [-quiet]")
		os.Exit(2)
	}
	logf := log.Printf
	if *quiet {
		logf = func(string, ...any) {}
	}
	tb := testbed.New(logf)
	if err := tb.Start(context.Background()); err != nil {
		log.Fatalf("tsecbench-sim: start the testbed: %v", err)
	}
	s := newSim(tb, *token, strings.Split(*second, ","))
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		tb.Close()
		log.Fatalf("tsecbench-sim: listen on %s: %v", *listen, err)
	}
	fmt.Printf("tsecbench-sim: listening on http://%s, %d challenges, token %q\n", ln.Addr().String(), len(tb.Challenges()), *token)
	srv := &http.Server{Handler: s, ReadHeaderTimeout: 10 * time.Second}
	if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
		log.Printf("tsecbench-sim: %v", err)
	}
	tb.Close()
}
