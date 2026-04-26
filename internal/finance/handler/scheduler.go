package handler

import (
	"database/sql"
	"log"
	"time"
)

func StartRecurringScheduler(db *sql.DB) {
	go func() {
		ticker := time.NewTicker(1 * time.Hour)
		for range ticker.C {
			// Placeholder: query recurring entries and create next period's entry
			log.Println("Recurring journal scheduler tick")
		}
	}()
}
