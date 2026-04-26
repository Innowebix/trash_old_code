package telemetry

import (
	"database/sql"
	"fmt"
	"log"
	_ "github.com/lib/pq"
)

func EnsureDatabase(url, dbName string) error {
	db, err := sql.Open("postgres", "postgres://postgres:innwebiix_dev@localhost:5432/postgres?sslmode=disable")
	if err != nil {
		return err
	}
	defer db.Close()

	var exists bool
	query := fmt.Sprintf("SELECT EXISTS(SELECT 1 FROM pg_database WHERE datname = '%s')", dbName)
	if err := db.QueryRow(query).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		_, err := db.Exec(fmt.Sprintf("CREATE DATABASE %s", dbName))
		if err != nil {
			return err
		}
		log.Printf("created database %s", dbName)
	}
	return nil
}
