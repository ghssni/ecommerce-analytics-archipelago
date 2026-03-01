# Automation Design Document

> How I'd automate recurring data requests, optimize slow queries, and integrate with external APIs.

---

## 3.1 Automation Opportunity Identification

### The Problem

The business team manually runs 4 reports on different schedules. That's not just tedious — it's risky. Manual processes get forgotten, run late, or produce inconsistent results when someone tweaks a query without telling anyone. Let's fix that.

### Approach: Keep It Simple Until Simple Breaks

I'd resist the urge to build a full-blown data platform on day one. The requirements are 4 scheduled reports, not a real-time streaming pipeline. Here's how I'd phase it:

**Phase 1 (Week 1): CLI + Cron**
Use the Go tool from Part 2 with system cron. Each report is a `--report` flag, output goes to a shared directory or gets pushed via API. This works, it's debuggable, and it gets the business team off manual work immediately.

**Phase 2 (Month 2-3): Move to a proper scheduler**
Once we have 5+ reports and need dependency management, alerting, and a UI for the business team to check status, migrate to something like:
- **Airflow** if we want full DAG orchestration (my go-to for data teams)
- **systemd timers + a simple dashboard** if we want to stay lightweight

**Phase 3 (When needed): Add a queue layer**
Only if we need to decouple report generation from delivery, or if reports start taking 30+ minutes and we need async processing.

### Architecture

```
┌─────────────────────────────────────────────────────┐
│                    Scheduler (cron / Airflow)         │
│                                                       │
│  ┌──────────┐  ┌──────────┐  ┌──────────┐  ┌──────┐ │
│  │ Mon 8am  │  │ Daily 7am│  │ Daily 9am│  │ 1st  │ │
│  │ Weekly   │  │ Low Stock│  │ Churn    │  │ Month│ │
│  │ Sales    │  │ Alert    │  │ Risk     │  │ Rev  │ │
│  └────┬─────┘  └────┬─────┘  └────┬─────┘  └──┬───┘ │
└───────┼──────────────┼──────────────┼───────────┼─────┘
        │              │              │           │
        v              v              v           v
┌─────────────────────────────────────────────────────┐
│              Go Analytics CLI Tool                    │
│  (connects to PG, runs query, exports results)       │
└──────────────────────┬──────────────────────────────┘
                       │
          ┌────────────┼────────────┐
          v            v            v
    ┌──────────┐ ┌──────────┐ ┌──────────┐
    │ JSON/CSV │ │ BI API   │ │ Slack/   │
    │ to S3/   │ │ Push     │ │ Email    │
    │ shared   │ │          │ │ Alert    │
    │ drive    │ │          │ │          │
    └──────────┘ └──────────┘ └──────────┘
```

### Technology Choices

| Component | Choice | Why |
|-----------|--------|-----|
| Scheduler | cron → Airflow | Start simple, migrate when complexity demands it |
| Runner | Go CLI (this tool) | Already built, handles DB + export + API |
| Notifications | Slack webhook | The team lives in Slack; email for escalations |
| File storage | Local → S3 | S3 when we need access control and versioning |
| Monitoring | Prometheus + Grafana | Query duration metrics, failure rates |

### Prioritization: What to Automate First

**Low Stock Alerts — automate this first.** Here's why:

1. **Runs daily** — highest frequency means highest manual effort saved
2. **Time-sensitive** — a missed stock alert means lost sales. A late weekly report is annoying but not catastrophic
3. **Simplest to implement** — it's a single query with a clear notification trigger (stock_status = 'Critical')
4. **Immediate business value** — the warehouse team gets proactive alerts instead of discovering stockouts reactively

After that: Daily churn risk → Weekly sales → Monthly revenue (descending frequency = descending priority).

### Handling 10 Concurrent Reports

The Go tool already handles this decently — each report is a separate process with its own database connection. But at 10 concurrent reports, we need to be deliberate:

1. **Connection pooling**: Cap at 10-15 database connections total across all report processes. The PostgreSQL default max is 100, but we shouldn't hog connections that the application needs.

2. **Read replica**: Point all report queries at a read replica. This is the single biggest thing you can do — it completely isolates analytical workloads from transactional traffic.

3. **Staggered scheduling**: Don't schedule all 10 reports at the same minute. Spread them across a 15-minute window. Most reports don't need to start at exactly 8:00 AM.

4. **Resource limits**: Use cgroups or container resource limits to prevent a runaway query from consuming all available memory.

5. **Query timeouts**: The Go tool already uses `context.WithTimeout`. Set a reasonable ceiling (5 minutes for most reports, 15 for heavy ones) and fail loudly if exceeded.

---

## 3.2 Query Performance Debugging

### The Slow Query

```sql
SELECT
    c.name, c.email,
    COUNT(o.id) as order_count,
    SUM(o.total_amount) as total_revenue
FROM customers c
LEFT JOIN orders o ON c.id = o.customer_id
WHERE o.order_date >= '2024-01-01'
GROUP BY c.id, c.name, c.email
HAVING COUNT(o.id) > 5
ORDER BY total_revenue DESC;
```

**Takes 45 seconds.** 2M customers, 15M orders, no indexes except PKs. Let's break down why.

### Root Cause Analysis

**Problem 1: The LEFT JOIN + WHERE combo is lying to you.**
The query uses `LEFT JOIN` but then filters on `o.order_date >= '2024-01-01'` in the WHERE clause. This effectively turns it into an INNER JOIN because any customer with no orders would have `o.order_date = NULL`, which fails the WHERE check. The planner might not optimize this well — it could still scan all 2M customers before filtering.

**Problem 2: Full table scan on orders.**
No index on `orders.order_date`, so filtering 15M orders to just 2024 requires scanning every single row. This alone probably accounts for 30+ seconds.

**Problem 3: Full table scan on the join.**
No index on `orders.customer_id`, so the hash join between customers and orders has to build a hash table of 15M order rows. That's a lot of memory pressure and potential disk spills.

**Problem 4: Sorting 2M grouped results.**
`ORDER BY total_revenue DESC` on the grouped result requires sorting. With HAVING filtering, the actual result set is probably small, but the planner might not know that upfront.

### Quick Fixes (Do These Today)

```sql
-- Fix 1: Add the most impactful index
CREATE INDEX idx_orders_customer_date ON orders (customer_id, order_date);

-- Fix 2: Add index on order_date for the range filter
CREATE INDEX idx_orders_date ON orders (order_date);
```

These two indexes alone should drop the query from 45 seconds to under 5 seconds. The composite index on `(customer_id, order_date)` lets PostgreSQL do an index-only scan for both the join and the date filter in one pass.

### Long-Term Solutions

1. **Partition the orders table by year/month.** With 15M rows and growing, partition pruning would let PostgreSQL skip entire year's worth of data without even checking an index.

2. **Materialized view for customer summaries.** If this query runs frequently, pre-compute the aggregations and refresh on a schedule:
   ```sql
   CREATE MATERIALIZED VIEW customer_order_summary AS
   SELECT customer_id, COUNT(*) as order_count, SUM(total_amount) as total_revenue, MAX(order_date) as last_order
   FROM orders WHERE status = 'completed'
   GROUP BY customer_id;
   ```

3. **Add `ANALYZE` to your maintenance schedule.** The planner needs accurate statistics to make good decisions. With 15M rows, auto-analyze might not run frequently enough.

### Optimized Query

```sql
-- Optimized version:
-- 1. Changed LEFT JOIN to INNER JOIN (the WHERE clause made it an inner join anyway)
-- 2. Added date filter on the join condition for clarity
-- 3. Used a CTE to pre-filter orders (helps the planner)
-- 4. Assumes indexes: orders(customer_id, order_date) and orders(order_date)

WITH recent_orders AS (
    -- Pre-filter to only 2024 orders. With an index on order_date,
    -- this is a fast range scan instead of a full table scan.
    SELECT 
        customer_id,
        id,
        total_amount
    FROM orders
    WHERE order_date >= '2024-01-01'
)
SELECT 
    c.name,
    c.email,
    COUNT(ro.id) AS order_count,
    SUM(ro.total_amount) AS total_revenue
FROM recent_orders ro
INNER JOIN customers c ON c.id = ro.customer_id
GROUP BY c.id, c.name, c.email
HAVING COUNT(ro.id) > 5
ORDER BY total_revenue DESC;
```

**Why this is faster:**
- `INNER JOIN` instead of the misleading `LEFT JOIN` — the planner knows it can use a hash join or merge join
- The CTE pre-filters orders to ~2024 data (maybe 3-5M rows instead of 15M) before the join
- With the suggested indexes, the CTE's filter is an index range scan
- The join uses the PK on customers, which is already indexed
- `HAVING COUNT > 5` eliminates most rows before the sort, making ORDER BY cheap

Expected improvement: **45 seconds → 1-3 seconds** with proper indexes.

---

## 3.3 REST API Integration: Scheduling

The daily sales push is implemented in the Go tool via `--report=daily-sales-push`. Here's how I'd schedule it in production:

### Option A: Cron (Simple)

```bash
# /etc/cron.d/ecommerce-analytics
# Push daily sales at 8:00 AM UTC every day
0 8 * * * analytics /usr/local/bin/analytics \
    --config=/etc/analytics/config.json \
    --report=daily-sales-push \
    >> /var/log/analytics/daily-push.log 2>&1
```

Add a health check cron that alerts if the log file hasn't been updated:

```bash
# Alert if daily push didn't run
30 8 * * * analytics /usr/local/bin/check-report-freshness.sh daily-push 30
```

### Option B: systemd Timer (Better)

```ini
# /etc/systemd/system/daily-sales-push.timer
[Unit]
Description=Daily sales push to BI platform

[Timer]
OnCalendar=*-*-* 08:00:00
Persistent=true          # Run missed executions after reboot
AccuracySec=1min

[Install]
WantedBy=timers.target
```

```ini
# /etc/systemd/system/daily-sales-push.service
[Unit]
Description=Push daily sales to BI platform
After=network-online.target

[Service]
Type=oneshot
ExecStart=/usr/local/bin/analytics --config=/etc/analytics/config.json --report=daily-sales-push
Restart=on-failure
RestartSec=60
# Retry up to 3 times if the service fails
StartLimitBurst=3
StartLimitIntervalSec=300

[Install]
WantedBy=multi-user.target
```

**Why systemd over cron?** Built-in logging (`journalctl -u daily-sales-push`), automatic restart on failure, dependency management (waits for network), and better visibility into what ran and when.

### Option C: Airflow DAG (When You Have Multiple Reports)

```python
# Simplified Airflow DAG
daily_sales_push = BashOperator(
    task_id='daily_sales_push',
    bash_command='/usr/local/bin/analytics --report=daily-sales-push --config=/etc/analytics/config.json',
    retries=3,
    retry_delay=timedelta(minutes=5),
    dag=dag,
)
```

I'd move to Airflow when we have 5+ scheduled reports with dependencies between them. For a single daily push, systemd is the right tool.
