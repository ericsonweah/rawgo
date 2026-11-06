package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	rawsql "rawgo.local/primitives/sql"
)

func main() {
	dsnFlag := flag.String("dsn", os.Getenv("RAWGO_SQL_DSN"), "MySQL/MariaDB DSN (if empty, provisions a disposable local server)")
	dialectFlag := flag.String("dialect", "mysql", "SQL dialect: mysql or mariadb")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	dsn := *dsnFlag
	dialect := rawsql.MySQL
	if *dialectFlag == "mariadb" {
		dialect = rawsql.MariaDB
	}

	var ephemeral *ephemeralServer
	if dsn == "" {
		var err error
		ephemeral, err = startEphemeralServer()
		if err != nil {
			fmt.Fprintf(os.Stderr, "rawgo-sql showcase: %v\n", err)
			os.Exit(1)
		}
		defer ephemeral.Close()
		dsn = ephemeral.DSN
		dialect = ephemeral.Dialect
		fmt.Printf("Provisioned disposable %s server (%s) at %s\n",
			dialect, ephemeral.Version, rawsql.RedactDSN(dsn))
	} else {
		fmt.Printf("Connecting to user-supplied %s server at %s\n",
			dialect, rawsql.RedactDSN(dsn))
	}

	runCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()

	summary, err := ExecuteAllScenarios(runCtx, dsn, dialect, os.Stdout)
	if err != nil {
		fmt.Fprintf(os.Stderr, "showcase failed: %s\n", rawsql.SanitizeText(err.Error()))
		os.Exit(1)
	}
	fmt.Printf("All 5 standalone rawgo-sql scenarios succeeded (Acct1=%s, Acct2=%s).\n",
		summary.FinalAccount1Balance, summary.FinalAccount2Balance)
}
