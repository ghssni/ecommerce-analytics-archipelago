# E-Commerce Order Analytics System

> A PostgreSQL + Go toolkit for automating e-commerce data analysis  built as a screening test submission.

## Table of Contents
- [Overview](#overview)
- [Part 1: Schema Analysis & SQL Queries](#part-1-schema-analysis--sql-queries)
- [Part 2: Go Automation Tool](#part-2-go-automation-tool)
- [Part 3: REST API Integration](#part-3-rest-api-integration)
- [Setup & Usage](#setup--usage)

---

## Overview

This project tackles a real-world scenario: an e-commerce company sitting on millions of rows of order data, with business teams constantly requesting reports. Instead of ad-hoc manual queries, we build a proper automation layer.

The stack is straightforward: PostgreSQL for the heavy analytical lifting, Go for the automation glue. No frameworks, no magic  just clean code that does what it says.

---

## Part 1: Schema Analysis & SQL Queries

### 1.1 Performance Issues

Let's be honest about what breaks when you throw 10M+ orders at this schema:

**1. Missing indexes everywhere.** The schema only has primary keys. Every `JOIN` between `orders` and `customers`, every filter on `order_date`, every lookup by `status`  all of these are doing full sequential scans. With 50M+ order items, that's painful.

**2. No partitioning on the orders table.** 10M orders in a single table means even indexed queries get sluggish over time. Date-range queries (which are 90% of business requests) would benefit massively from range partitioning by `order_date`.

**3. The `total_amount` on orders is denormalized but not maintained.** There's no trigger or constraint ensuring `orders.total_amount` matches `SUM(order_items.quantity * order_items.unit_price)`. This will drift and cause trust issues with business users.

**4. VARCHAR for status and country.** With millions of rows, storing repeated strings like `'completed'` or `'Indonesia'` is wasteful. These should be normalized into lookup tables or at least use ENUMs.

**5. No composite indexes for common query patterns.** Business queries almost always filter by date + status, or aggregate by customer + date range. Without composite indexes, the planner can't optimize these.

### Index Recommendations

Here are 5 indexes I'd add on day one:

```sql
-- 1. Orders by customer: Every customer-level report joins on this.
--    Covering index includes order_date to avoid table lookups for date-filtered queries.
CREATE INDEX idx_orders_customer_date ON orders (customer_id, order_date);

-- 2. Orders by status + date: "Show me completed orders this month" is asked daily.
--    Partial index on completed orders would be even better for the most common filter.
CREATE INDEX idx_orders_status_date ON orders (status, order_date);

-- 3. Order items by order: Every order detail lookup needs this.
--    Include product_id to support joins without hitting the main table.
CREATE INDEX idx_order_items_order_product ON order_items (order_id, product_id);

-- 4. Order items by product: Product performance queries aggregate by product.
--    Essential for inventory and sales reports.
CREATE INDEX idx_order_items_product ON order_items (product_id);

-- 5. Customers by country: Regional reports and segmentation queries.
--    Also useful for compliance and localization features.
CREATE INDEX idx_customers_country ON customers (country);
```

**Why these specifically?** I looked at the 6 queries in Part 1.2  every single one touches `orders.customer_id`, `orders.order_date`, or `order_items.order_id`. These indexes cover the hot paths.

### Schema Improvements

**1. Add a `completed_at` timestamp to orders.**
Right now, `order_date` is ambiguous  is it when the order was placed or completed? For accurate revenue reporting, you need to know when money actually came in. I'd add `completed_at TIMESTAMP` and use that for financial reports.

**2. Normalize `status` into an ENUM or lookup table.**
```sql
CREATE TYPE order_status AS ENUM ('pending', 'completed', 'cancelled', 'refunded');
```
This saves storage (1 byte vs 10+ bytes per row), prevents typos like `'Completed'` vs `'completed'`, and makes the planner's life easier.

**3. Add `created_at` / `updated_at` to order_items.**
Right now there's no audit trail on line items. If someone modifies an order, you can't tell when. For a table with 50M+ rows, this matters for debugging and incremental ETL.

---

## Part 2: Go Automation Tool

### Project Structure

```
ecommerce-analytics-archipelago/
├── cmd/
│   └── analytics/             -- Binary entry point (one folder per binary)
│       └── main.go            -- CLI flag parsing, orchestration
├── internal/                  -- Private packages (Go convention: can't be imported by external modules)
│   ├── config/config.go       -- Configuration management (env vars, JSON file)
│   ├── database/db.go         -- Connection pooling, health checks
│   ├── queries/queries.go     -- SQL query definitions and execution
│   ├── export/export.go       -- JSON/CSV file export
│   └── api/client.go          -- REST API integration (Part 3)
├── sql/
│   └── queries.sql            -- All 6 analytical queries with comments
├── docs/
│   ├── AUTOMATION_DESIGN.md   -- Part 3 system design answers
│   └── sample_output/         -- Example JSON report outputs
├── Makefile                   -- Build, run, test shortcuts
├── config.json.example        -- Config template
├── .env.example               -- Environment variable template
├── go.mod / go.sum            -- Go module dependencies
└── README.md                  -- This file
```

**Why this layout?**
- Follows the [Go standard project layout](https://github.com/golang-standards/project-layout) conventions
- `cmd/analytics/`  the subfolder name becomes the binary name when you run `go build`
- `internal/`  Go enforces that these packages can only be imported within this module, not by external code. Perfect for business logic that shouldn't be a public API.
- `sql/` separate from Go code  makes it easy for DBAs or analysts to review queries without digging through Go files

**Design decisions:**
- Used `database/sql` with `pgx` driver  it's the fastest PostgreSQL driver for Go and supports all PG-specific types natively.
- Queries are stored as constants, not loaded from files. In production I might use embedded SQL files, but for a CLI tool, constants are simpler to reason about.
- The export layer is interface-based so adding CSV or other formats is just implementing `Exporter`.
- Connection pooling is configured with sensible defaults (max 10 connections, 5 min lifetime) but can be tuned via config.

### Setup & Usage

**Prerequisites:**
- Go 1.21+
- PostgreSQL 14+
- The schema from Part 1 loaded into your database

**Configuration:**

Copy the example config:
```bash
cp config.json.example config.json
```

Or use environment variables:
```bash
export DB_HOST=localhost
export DB_PORT=5432
export DB_NAME=ecommerce
export DB_USER=postgres
export DB_PASSWORD=yourpassword
export DB_SSLMODE=disable
```

**Building and running:**

```bash
# Using Makefile (recommended)
make build                    # Compiles to bin/analytics
make list                     # Show all available reports
make run ARGS="--report=rfm-analysis --output=reports/"
make dry-run REPORT=cohort-analysis

# Or manually with go build
go build -o bin/analytics ./cmd/analytics/

# Generate reports
./bin/analytics --report=cohort-analysis --output=reports/
./bin/analytics --report=rfm-analysis --output=reports/
./bin/analytics --report=product-performance --start-date=2024-01-01 --end-date=2024-12-31

# Push daily sales to BI platform
./bin/analytics --report=daily-sales-push --api-token=your_bearer_token

# Dry run  just show the SQL without executing
./bin/analytics --report=cohort-analysis --dry-run

# Use config file
./bin/analytics --config=config.json --report=rfm-analysis

# Export as CSV instead of JSON
./bin/analytics --report=rfm-analysis --format=csv
```

**Available reports:**
| Flag | Description | Query |
|------|-------------|-------|
| `cohort-analysis` | Monthly customer cohort with retention rates | Query 1 |
| `product-performance` | Product ranking with category breakdowns | Query 2 |
| `rfm-analysis` | Customer RFM segmentation | Query 3 |
| `sales-trends` | Daily sales with anomaly detection | Query 4 |
| `inventory-status` | Stock levels and reorder recommendations | Query 5 |
| `daily-sales-push` | Push daily summary to BI API | Part 3 |

---

## Part 3: REST API Integration

The `daily-sales-push` report command:
1. Queries the database for yesterday's sales summary
2. Formats the payload per the BI platform's API spec
3. Sends it via POST with Bearer authentication
4. Retries up to 3 times with exponential backoff on failure
5. Logs the response for audit

**Scheduling with cron:**
```bash
# Run daily at 8:00 AM
0 8 * * * /usr/local/bin/analytics --config=/etc/analytics/config.json --report=daily-sales-push >> /var/log/analytics/daily-push.log 2>&1
```

For production, I'd use systemd timers instead of cron  they handle logging, failure notifications, and dependency management better. See `AUTOMATION_DESIGN.md` for the full architecture.

---

## Assumptions

A few things I assumed while building this:

1. **Timezone:** All timestamps are in UTC. Business reports should convert to local time at the presentation layer.
2. **"Last completed month"** in Query 2 means the most recent full calendar month relative to `CURRENT_DATE`.
3. **RFM scoring** uses fixed thresholds (as specified) for Recency and Frequency, and percentile-based scoring for Monetary.
4. **Zero-order days** in Query 4 are generated using `generate_series` and LEFT JOINed  this ensures no gaps in the time series.
5. **Stock calculations** assume constant daily sales rate  in reality you'd want a weighted average favoring recent weeks.
6. The Go tool connects to a local PostgreSQL instance for development. Production would use connection strings with SSL.

---

## What I'd Do Differently in Production

- **Materialized views** for the heavy aggregation queries, refreshed on a schedule
- **Read replicas** for report queries so we don't hammer the primary
- **Query result caching** with Redis for reports that don't need real-time data
- **Alerting** on query execution time  if a report suddenly takes 10x longer, something changed
- **Incremental processing** instead of full scans where possible (e.g., only process new orders since last run)