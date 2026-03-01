package database

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"time"

	"ecommerce-analytics-archipelago/internal/config"

	_ "github.com/jackc/pgx/v5/stdlib"
)

// DB wraps the standard sql.DB with some convenience methods
type DB struct {
	conn *sql.DB
}

// New creates a new database connection with sensible pooling defaults
func New(cfg config.DatabaseConfig) (*DB, error) {
	connStr := cfg.ConnectionString()

	db, err := sql.Open("pgx", connStr)
	if err != nil {
		return nil, fmt.Errorf("opening database connection: %w", err)
	}

	// Connection pool settings
	// Max 10 connections should be more than enough for a CLI tool
	db.SetMaxOpenConns(10)
	db.SetMaxIdleConns(5)
	db.SetConnMaxLifetime(5 * time.Minute)

	// Verify the connection actually works
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("pinging database: %w", err)
	}

	log.Println("✓ Connected to PostgreSQL")
	return &DB{conn: db}, nil
}

// Close cleanly shuts down the connection pool
func (d *DB) Close() error {
	log.Println("Closing database connection pool")
	return d.conn.Close()
}

// QueryResult holds the result of a dynamic query
type QueryResult struct {
	Columns []string
	Rows    []map[string]interface{}
}

// ExecuteQuery runs a SQL query and returns results as a slice of maps.
// This generic approach lets us handle any query without defining structs
// for each report type — important when the queries come from Part 1.
func (d *DB) ExecuteQuery(ctx context.Context, query string, args ...interface{}) (*QueryResult, error) {
	start := time.Now()

	rows, err := d.conn.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("executing query: %w", err)
	}
	defer rows.Close()

	// Get column names dynamically
	columns, err := rows.Columns()
	if err != nil {
		return nil, fmt.Errorf("getting columns: %w", err)
	}

	result := &QueryResult{
		Columns: columns,
		Rows:    make([]map[string]interface{}, 0),
	}

	// Scan rows into generic maps
	for rows.Next() {
		// Create a slice of interface{} to hold each column's value
		values := make([]interface{}, len(columns))
		valuePtrs := make([]interface{}, len(columns))
		for i := range values {
			valuePtrs[i] = &values[i]
		}

		if err := rows.Scan(valuePtrs...); err != nil {
			return nil, fmt.Errorf("scanning row: %w", err)
		}

		// Build a map for this row
		row := make(map[string]interface{})
		for i, col := range columns {
			val := values[i]
			// Convert byte slices to strings for JSON compatibility
			if b, ok := val.([]byte); ok {
				row[col] = string(b)
			} else {
				row[col] = val
			}
		}
		result.Rows = append(result.Rows, row)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterating rows: %w", err)
	}

	elapsed := time.Since(start)
	log.Printf("✓ Query executed in %v — %d rows returned", elapsed, len(result.Rows))

	return result, nil
}
