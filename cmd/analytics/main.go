package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"ecommerce-analytics-archipelago/internal/api"
	"ecommerce-analytics-archipelago/internal/config"
	"ecommerce-analytics-archipelago/internal/database"
	"ecommerce-analytics-archipelago/internal/export"
	"ecommerce-analytics-archipelago/internal/queries"
)

func main() {
	// CLI flags
	reportFlag := flag.String("report", "", "Report to generate (see --list for options)")
	outputDir := flag.String("output", "reports/", "Output directory for generated reports")
	configPath := flag.String("config", "", "Path to config.json (optional, uses env vars if not set)")
	startDate := flag.String("start-date", "", "Start date filter (YYYY-MM-DD)")
	endDate := flag.String("end-date", "", "End date filter (YYYY-MM-DD)")
	format := flag.String("format", "json", "Output format: json or csv")
	dryRun := flag.Bool("dry-run", false, "Show the SQL query without executing it")
	apiToken := flag.String("api-token", "", "Bearer token for BI platform API (for daily-sales-push)")
	listReports := flag.Bool("list", false, "List all available reports")
	flag.Parse()

	// Set up logging
	log.SetFlags(log.Ldate | log.Ltime | log.Lmsgprefix)
	log.SetPrefix("[analytics] ")

	// List reports and exit
	if *listReports {
		printAvailableReports()
		return
	}

	if *reportFlag == "" {
		fmt.Println("Usage: analytics --report=<name> [options]")
		fmt.Println()
		fmt.Println("Run with --list to see available reports")
		fmt.Println("Run with --help for all options")
		os.Exit(1)
	}

	// Handle the API push command separately
	if *reportFlag == "daily-sales-push" {
		runDailySalesPush(*configPath, *apiToken)
		return
	}

	// Look up the requested report
	registry := queries.Registry()
	report, ok := registry[*reportFlag]
	if !ok {
		fmt.Fprintf(os.Stderr, "Unknown report: %s\n\nAvailable reports:\n", *reportFlag)
		for name, r := range registry {
			fmt.Fprintf(os.Stderr, "  %-25s %s\n", name, r.Description)
		}
		os.Exit(1)
	}

	// Dry run: just print the SQL
	if *dryRun {
		fmt.Println("-- Report:", report.Name)
		fmt.Println("-- Description:", report.Description)
		fmt.Println()
		fmt.Println(report.SQL)
		return
	}

	// Load config
	cfg, err := config.Load(*configPath)
	if err != nil {
		log.Fatalf("Failed to load config: %v", err)
	}

	// Connect to database
	db, err := database.New(cfg.Database)
	if err != nil {
		log.Fatalf("Failed to connect to database: %v", err)
	}
	defer db.Close()

	// Build query arguments
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	log.Printf("Generating report: %s", report.Name)

	var result *database.QueryResult
	if report.HasDateRange && (*startDate != "" || *endDate != "") {
		// Reports with date range support
		var start, end interface{}
		if *startDate != "" {
			start = *startDate
		}
		if *endDate != "" {
			end = *endDate
		}
		result, err = db.ExecuteQuery(ctx, report.SQL, start, end)
	} else if report.HasDateRange {
		// Use default date range (NULL = let the query use its defaults)
		result, err = db.ExecuteQuery(ctx, report.SQL, nil, nil)
	} else {
		result, err = db.ExecuteQuery(ctx, report.SQL)
	}

	if err != nil {
		log.Fatalf("Query execution failed: %v", err)
	}

	// Export results
	exporter, err := export.NewExporter(*format)
	if err != nil {
		log.Fatalf("Invalid format: %v", err)
	}

	filePath, err := exporter.Export(result, *outputDir, *reportFlag)
	if err != nil {
		log.Fatalf("Export failed: %v", err)
	}

	fmt.Printf("\n✓ Report saved to: %s\n", filePath)
}

func runDailySalesPush(configPath, token string) {
	cfg, err := config.Load(configPath)
	if err != nil {
		log.Fatalf("Failed to load config: %v", err)
	}

	// Token from flag overrides config
	if token != "" {
		cfg.API.Token = token
	}

	if cfg.API.Token == "" {
		log.Fatal("API token is required for daily-sales-push. Use --api-token=<token> or set API_TOKEN env var")
	}

	db, err := database.New(cfg.Database)
	if err != nil {
		log.Fatalf("Failed to connect to database: %v", err)
	}
	defer db.Close()

	client := api.NewClient(cfg.API.BaseURL, cfg.API.Token)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	if err := client.PushDailySales(ctx, db); err != nil {
		log.Fatalf("Failed to push daily sales: %v", err)
	}

	fmt.Println("\n✓ Daily sales report pushed to BI platform")
}

func printAvailableReports() {
	registry := queries.Registry()

	fmt.Println("Available Reports:")
	fmt.Println(strings.Repeat("-", 60))

	for name, report := range registry {
		dateRange := ""
		if report.HasDateRange {
			dateRange = " (supports --start-date / --end-date)"
		}
		fmt.Printf("  %-25s %s%s\n", name, report.Description, dateRange)
	}

	fmt.Println()
	fmt.Printf("  %-25s %s\n", "daily-sales-push", "Push daily summary to BI platform API")
	fmt.Println()
	fmt.Println("Usage:")
	fmt.Println("  analytics --report=<name> --output=reports/")
	fmt.Println("  analytics --report=<name> --dry-run")
	fmt.Println("  analytics --report=<name> --format=csv")
}