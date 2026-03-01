package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"time"

	"ecommerce-analytics-archipelago/internal/database"
	"ecommerce-analytics-archipelago/internal/queries"
)

// Client handles communication with the BI platform API
type Client struct {
	baseURL    string
	token      string
	httpClient *http.Client
	maxRetries int
}

// DailySalesPayload matches the BI platform's expected format
type DailySalesPayload struct {
	ReportType  string          `json:"report_type"`
	Date        string          `json:"date"`
	Data        DailySalesData  `json:"data"`
	GeneratedAt string          `json:"generated_at"`
}

type DailySalesData struct {
	TotalRevenue      float64 `json:"total_revenue"`
	TotalOrders       int     `json:"total_orders"`
	AverageOrderValue float64 `json:"average_order_value"`
	TopCategory       string  `json:"top_category"`
}

// NewClient creates a new API client with sensible defaults
func NewClient(baseURL, token string) *Client {
	return &Client{
		baseURL: baseURL,
		token:   token,
		httpClient: &http.Client{
			Timeout: 30 * time.Second,
		},
		maxRetries: 3,
	}
}

// PushDailySales queries the database for yesterday's summary and sends it to the BI platform.
// It handles retries with exponential backoff — because external APIs are flaky.
func (c *Client) PushDailySales(ctx context.Context, db *database.DB) error {
	yesterday := time.Now().AddDate(0, 0, -1).Format("2006-01-02")
	log.Printf("Generating daily sales report for %s", yesterday)

	// Query the database
	query := queries.DailySalesSummary()
	result, err := db.ExecuteQuery(ctx, query, yesterday)
	if err != nil {
		return fmt.Errorf("querying daily sales: %w", err)
	}

	if len(result.Rows) == 0 {
		log.Println("⚠ No sales data found for", yesterday)
		return nil
	}

	// Build the payload from query results
	row := result.Rows[0]
	payload := DailySalesPayload{
		ReportType: "daily_sales",
		Date:       yesterday,
		Data: DailySalesData{
			TotalRevenue:      toFloat64(row["total_revenue"]),
			TotalOrders:       toInt(row["total_orders"]),
			AverageOrderValue: toFloat64(row["average_order_value"]),
			TopCategory:       toString(row["top_category"]),
		},
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
	}

	// Send with retries
	return c.sendWithRetry(ctx, payload)
}

func (c *Client) sendWithRetry(ctx context.Context, payload DailySalesPayload) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshaling payload: %w", err)
	}

	endpoint := fmt.Sprintf("%s/v1/reports", c.baseURL)

	for attempt := 0; attempt <= c.maxRetries; attempt++ {
		if attempt > 0 {
			// Exponential backoff: 1s, 2s, 4s
			backoff := time.Duration(math.Pow(2, float64(attempt-1))) * time.Second
			log.Printf("Retry %d/%d — waiting %v", attempt, c.maxRetries, backoff)
			
			select {
			case <-time.After(backoff):
			case <-ctx.Done():
				return ctx.Err()
			}
		}

		req, err := http.NewRequestWithContext(ctx, "POST", endpoint, bytes.NewReader(body))
		if err != nil {
			return fmt.Errorf("creating request: %w", err)
		}

		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+c.token)

		resp, err := c.httpClient.Do(req)
		if err != nil {
			log.Printf("✗ Request failed (attempt %d): %v", attempt+1, err)
			continue
		}

		respBody, _ := io.ReadAll(resp.Body)
		resp.Body.Close()

		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			log.Printf("✓ Daily sales report pushed successfully (HTTP %d)", resp.StatusCode)
			return nil
		}

		// Don't retry client errors (4xx) — something is wrong with our request
		if resp.StatusCode >= 400 && resp.StatusCode < 500 {
			return fmt.Errorf("API client error (HTTP %d): %s", resp.StatusCode, string(respBody))
		}

		// Server errors (5xx) are retriable
		log.Printf("✗ API server error (HTTP %d) — attempt %d/%d", resp.StatusCode, attempt+1, c.maxRetries+1)
	}

	return fmt.Errorf("failed to push report after %d attempts", c.maxRetries+1)
}

// Helper functions for type conversion from database results
func toFloat64(v interface{}) float64 {
	switch val := v.(type) {
	case float64:
		return val
	case float32:
		return float64(val)
	case int64:
		return float64(val)
	case string:
		var f float64
		fmt.Sscanf(val, "%f", &f)
		return f
	default:
		return 0
	}
}

func toInt(v interface{}) int {
	switch val := v.(type) {
	case int64:
		return int(val)
	case int32:
		return int(val)
	case float64:
		return int(val)
	case string:
		var i int
		fmt.Sscanf(val, "%d", &i)
		return i
	default:
		return 0
	}
}

func toString(v interface{}) string {
	if v == nil {
		return "N/A"
	}
	return fmt.Sprintf("%v", v)
}
