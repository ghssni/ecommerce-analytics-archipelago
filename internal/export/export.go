package export

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"ecommerce-analytics-archipelago/internal/database"
)

// Exporter defines the interface for different output formats.
// Adding a new format (e.g., Parquet) just means implementing this.
type Exporter interface {
	Export(result *database.QueryResult, outputDir string, reportName string) (string, error)
}

// JSONExporter writes query results as formatted JSON
type JSONExporter struct{}

// CSVExporter writes query results as CSV
type CSVExporter struct{}

// ReportOutput is the JSON envelope for exported reports
type ReportOutput struct {
	ReportName  string                   `json:"report_name"`
	GeneratedAt string                   `json:"generated_at"`
	RowCount    int                      `json:"row_count"`
	Columns     []string                 `json:"columns"`
	Data        []map[string]interface{} `json:"data"`
}

func (e *JSONExporter) Export(result *database.QueryResult, outputDir string, reportName string) (string, error) {
	if err := os.MkdirAll(outputDir, 0755); err != nil {
		return "", fmt.Errorf("creating output directory: %w", err)
	}

	timestamp := time.Now().Format("2006-01-02_150405")
	filename := fmt.Sprintf("%s_%s.json", reportName, timestamp)
	filePath := filepath.Join(outputDir, filename)

	output := ReportOutput{
		ReportName:  reportName,
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		RowCount:    len(result.Rows),
		Columns:     result.Columns,
		Data:        result.Rows,
	}

	data, err := json.MarshalIndent(output, "", "  ")
	if err != nil {
		return "", fmt.Errorf("marshaling JSON: %w", err)
	}

	if err := os.WriteFile(filePath, data, 0644); err != nil {
		return "", fmt.Errorf("writing file: %w", err)
	}

	log.Printf("✓ Report exported to %s (%d rows)", filePath, len(result.Rows))
	return filePath, nil
}

func (e *CSVExporter) Export(result *database.QueryResult, outputDir string, reportName string) (string, error) {
	if err := os.MkdirAll(outputDir, 0755); err != nil {
		return "", fmt.Errorf("creating output directory: %w", err)
	}

	timestamp := time.Now().Format("2006-01-02_150405")
	filename := fmt.Sprintf("%s_%s.csv", reportName, timestamp)
	filePath := filepath.Join(outputDir, filename)

	file, err := os.Create(filePath)
	if err != nil {
		return "", fmt.Errorf("creating file: %w", err)
	}
	defer file.Close()

	writer := csv.NewWriter(file)
	defer writer.Flush()

	// Write header
	if err := writer.Write(result.Columns); err != nil {
		return "", fmt.Errorf("writing header: %w", err)
	}

	// Write rows
	for _, row := range result.Rows {
		record := make([]string, len(result.Columns))
		for i, col := range result.Columns {
			record[i] = fmt.Sprintf("%v", row[col])
		}
		if err := writer.Write(record); err != nil {
			return "", fmt.Errorf("writing row: %w", err)
		}
	}

	log.Printf("✓ Report exported to %s (%d rows)", filePath, len(result.Rows))
	return filePath, nil
}

// NewExporter returns the appropriate exporter based on format string
func NewExporter(format string) (Exporter, error) {
	switch format {
	case "json":
		return &JSONExporter{}, nil
	case "csv":
		return &CSVExporter{}, nil
	default:
		return nil, fmt.Errorf("unsupported format: %s (use 'json' or 'csv')", format)
	}
}
