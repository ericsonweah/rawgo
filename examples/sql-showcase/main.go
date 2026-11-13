package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	rawsql "github.com/ericsonweah/rawgo/primitives/sql"
)

func main() {
	dsnFlag := flag.String("dsn", os.Getenv("RAWGO_SQL_DSN"), "MySQL/MariaDB/PostgreSQL DSN (if empty, provisions a disposable local server)")
	dialectFlag := flag.String("dialect", "mysql", "SQL dialect: mysql, mariadb, or postgres")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	dsn := *dsnFlag
	dialect := rawsql.MySQL
	switch strings.ToLower(strings.TrimSpace(*dialectFlag)) {
	case "mariadb":
		dialect = rawsql.MariaDB
	case "postgres", "postgresql", "pg":
		dialect = rawsql.Postgres
	}

	var ephemeral *ephemeralServer
	if dsn == "" {
		var err error
		ephemeral, err = startEphemeralServerForDialect(*dialectFlag)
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
	fmt.Printf("All standalone rawgo-sql scenarios succeeded on %s (Acct1=%s, Acct2=%s).\n",
		dialect.Name(), summary.FinalAccount1Balance, summary.FinalAccount2Balance)
}
