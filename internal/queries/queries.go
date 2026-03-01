package queries

// Report defines a named report with its SQL query and description
type Report struct {
	Name        string
	Description string
	SQL         string
	// HasDateRange indicates whether this report supports --start-date / --end-date
	HasDateRange bool
}

// Registry returns all available reports keyed by their CLI flag name
func Registry() map[string]Report {
	return map[string]Report{
		"cohort-analysis":       CohortAnalysis(),
		"product-performance":   ProductPerformance(),
		"rfm-analysis":          RFMAnalysis(),
		"sales-trends":          SalesTrends(),
		"inventory-status":      InventoryStatus(),
	}
}

// CohortAnalysis — Query 1: Monthly customer cohorts with retention
func CohortAnalysis() Report {
	return Report{
		Name:         "Customer Cohort Analysis",
		Description:  "Monthly acquisition cohorts with retention rates and running totals",
		HasDateRange: true,
		SQL: `
WITH customer_first_order AS (
    SELECT 
        c.id AS customer_id,
        DATE_TRUNC('month', MIN(o.order_date)) AS cohort_month,
        MIN(o.order_date) AS first_order_date
    FROM customers c
    INNER JOIN orders o ON c.id = o.customer_id
    WHERE o.status = 'completed'
      AND o.order_date >= COALESCE($1::timestamp, '2024-01-01')
      AND o.order_date < COALESCE($2::timestamp, '2025-01-01')
    GROUP BY c.id
),
cohort_revenue AS (
    SELECT 
        cfo.customer_id,
        cfo.cohort_month,
        SUM(o.total_amount) AS first_month_revenue
    FROM customer_first_order cfo
    INNER JOIN orders o ON cfo.customer_id = o.customer_id
    WHERE o.status = 'completed'
      AND DATE_TRUNC('month', o.order_date) = cfo.cohort_month
    GROUP BY cfo.customer_id, cfo.cohort_month
),
retention_check AS (
    SELECT 
        cfo.customer_id,
        cfo.cohort_month,
        CASE 
            WHEN EXISTS (
                SELECT 1 FROM orders o
                WHERE o.customer_id = cfo.customer_id
                  AND o.status = 'completed'
                  AND DATE_TRUNC('month', o.order_date) = cfo.cohort_month + INTERVAL '1 month'
            ) THEN 1
            ELSE 0
        END AS retained
    FROM customer_first_order cfo
),
cohort_summary AS (
    SELECT 
        cfo.cohort_month,
        COUNT(DISTINCT cfo.customer_id) AS new_customers,
        COALESCE(SUM(cr.first_month_revenue), 0) AS cohort_first_month_revenue,
        SUM(rc.retained) AS retained_customers
    FROM customer_first_order cfo
    LEFT JOIN cohort_revenue cr 
        ON cfo.customer_id = cr.customer_id AND cfo.cohort_month = cr.cohort_month
    LEFT JOIN retention_check rc 
        ON cfo.customer_id = rc.customer_id AND cfo.cohort_month = rc.cohort_month
    GROUP BY cfo.cohort_month
)
SELECT 
    TO_CHAR(cohort_month, 'YYYY-MM') AS cohort_month,
    new_customers,
    ROUND(cohort_first_month_revenue, 2) AS first_month_revenue,
    SUM(new_customers) OVER (ORDER BY cohort_month) AS running_total_customers,
    ROUND(
        (retained_customers::DECIMAL / NULLIF(new_customers, 0)) * 100, 2
    ) AS retention_rate_pct
FROM cohort_summary
ORDER BY cohort_month;`,
	}
}

// ProductPerformance — Query 2: Product ranking with category context
func ProductPerformance() Report {
	return Report{
		Name:         "Product Performance Report",
		Description:  "Product revenue rankings within categories with MoM comparison",
		HasDateRange: false,
		SQL: `
WITH product_alltime AS (
    SELECT 
        p.id AS product_id,
        p.name AS product_name,
        p.category,
        SUM(oi.quantity * oi.unit_price) AS total_revenue,
        SUM(oi.quantity) AS total_units_sold
    FROM products p
    INNER JOIN order_items oi ON p.id = oi.product_id
    INNER JOIN orders o ON oi.order_id = o.id
    WHERE o.status = 'completed'
    GROUP BY p.id, p.name, p.category
),
monthly_revenue AS (
    SELECT 
        oi.product_id,
        DATE_TRUNC('month', o.order_date) AS revenue_month,
        SUM(oi.quantity * oi.unit_price) AS month_revenue
    FROM order_items oi
    INNER JOIN orders o ON oi.order_id = o.id
    WHERE o.status = 'completed'
      AND DATE_TRUNC('month', o.order_date) IN (
          DATE_TRUNC('month', CURRENT_DATE) - INTERVAL '1 month',
          DATE_TRUNC('month', CURRENT_DATE) - INTERVAL '2 months'
      )
    GROUP BY oi.product_id, DATE_TRUNC('month', o.order_date)
),
mom_comparison AS (
    SELECT 
        product_id,
        MAX(CASE 
            WHEN revenue_month = DATE_TRUNC('month', CURRENT_DATE) - INTERVAL '1 month' 
            THEN month_revenue END) AS last_month_revenue,
        MAX(CASE 
            WHEN revenue_month = DATE_TRUNC('month', CURRENT_DATE) - INTERVAL '2 months' 
            THEN month_revenue END) AS prev_month_revenue
    FROM monthly_revenue
    GROUP BY product_id
)
SELECT 
    pa.product_name,
    pa.category,
    ROUND(pa.total_revenue, 2) AS total_revenue,
    pa.total_units_sold,
    RANK() OVER (PARTITION BY pa.category ORDER BY pa.total_revenue DESC) AS category_revenue_rank,
    ROUND(
        (pa.total_revenue / NULLIF(SUM(pa.total_revenue) OVER (PARTITION BY pa.category), 0)) * 100, 2
    ) AS pct_of_category_revenue,
    ROUND(
        CASE 
            WHEN mom.prev_month_revenue IS NOT NULL AND mom.prev_month_revenue > 0
            THEN ((mom.last_month_revenue - mom.prev_month_revenue) / mom.prev_month_revenue) * 100
            ELSE NULL 
        END, 2
    ) AS mom_revenue_change_pct,
    CASE 
        WHEN PERCENT_RANK() OVER (PARTITION BY pa.category ORDER BY pa.total_revenue DESC) <= 0.20
        THEN 'Yes'
        ELSE 'No'
    END AS is_top_20_pct
FROM product_alltime pa
LEFT JOIN mom_comparison mom ON pa.product_id = mom.product_id
ORDER BY pa.category, RANK() OVER (PARTITION BY pa.category ORDER BY pa.total_revenue DESC);`,
	}
}

// RFMAnalysis — Query 3: Customer segmentation
func RFMAnalysis() Report {
	return Report{
		Name:         "RFM Customer Segmentation",
		Description:  "Recency-Frequency-Monetary analysis with customer segments",
		HasDateRange: false,
		SQL: `
WITH customer_rfm_raw AS (
    SELECT 
        c.id AS customer_id,
        c.name,
        c.email,
        CURRENT_DATE - MAX(o.order_date)::DATE AS recency_days,
        COUNT(DISTINCT o.id) AS frequency,
        COALESCE(SUM(o.total_amount), 0) AS monetary
    FROM customers c
    INNER JOIN orders o ON c.id = o.customer_id
    WHERE o.status = 'completed'
    GROUP BY c.id, c.name, c.email
),
customer_rfm_scored AS (
    SELECT 
        customer_id, name, email, recency_days, frequency,
        ROUND(monetary, 2) AS monetary,
        CASE 
            WHEN recency_days <= 30 THEN 5
            WHEN recency_days <= 90 THEN 4
            WHEN recency_days <= 180 THEN 3
            WHEN recency_days <= 365 THEN 2
            ELSE 1
        END AS r_score,
        CASE 
            WHEN frequency >= 20 THEN 5
            WHEN frequency >= 10 THEN 4
            WHEN frequency >= 5 THEN 3
            WHEN frequency >= 3 THEN 2
            ELSE 1
        END AS f_score,
        NTILE(5) OVER (ORDER BY monetary ASC) AS m_score
    FROM customer_rfm_raw
)
SELECT 
    name, email, recency_days, frequency, monetary,
    r_score, f_score, m_score,
    (r_score + f_score + m_score) AS rfm_score,
    CASE 
        WHEN (r_score + f_score + m_score) >= 12 THEN 'Champions'
        WHEN (r_score + f_score + m_score) >= 9 THEN 'Loyal'
        WHEN (r_score + f_score + m_score) >= 6 THEN 'At Risk'
        ELSE 'Lost'
    END AS segment
FROM customer_rfm_scored
ORDER BY rfm_score DESC, monetary DESC;`,
	}
}

// SalesTrends — Query 4: Daily sales with anomaly detection
func SalesTrends() Report {
	return Report{
		Name:         "Sales Trend Analysis",
		Description:  "Daily sales with 7-day moving averages and anomaly detection",
		HasDateRange: false,
		SQL: `
WITH date_series AS (
    SELECT d::DATE AS report_date
    FROM generate_series(
        CURRENT_DATE - INTERVAL '90 days',
        CURRENT_DATE - INTERVAL '1 day',
        '1 day'::INTERVAL
    ) AS d
),
daily_sales AS (
    SELECT 
        o.order_date::DATE AS order_day,
        COUNT(o.id) AS total_orders,
        COALESCE(SUM(o.total_amount), 0) AS total_revenue
    FROM orders o
    WHERE o.status = 'completed'
      AND o.order_date >= CURRENT_DATE - INTERVAL '90 days'
      AND o.order_date < CURRENT_DATE
    GROUP BY o.order_date::DATE
),
daily_filled AS (
    SELECT 
        ds.report_date,
        COALESCE(d.total_orders, 0) AS total_orders,
        COALESCE(d.total_revenue, 0) AS total_revenue,
        TO_CHAR(ds.report_date, 'Day') AS day_of_week
    FROM date_series ds
    LEFT JOIN daily_sales d ON ds.report_date = d.order_day
),
daily_with_avg AS (
    SELECT 
        report_date, total_orders,
        ROUND(total_revenue, 2) AS total_revenue,
        day_of_week,
        ROUND(AVG(total_revenue) OVER (
            ORDER BY report_date ROWS BETWEEN 6 PRECEDING AND CURRENT ROW
        ), 2) AS revenue_7d_avg,
        ROUND(AVG(total_orders) OVER (
            ORDER BY report_date ROWS BETWEEN 6 PRECEDING AND CURRENT ROW
        ), 2) AS orders_7d_avg
    FROM daily_filled
)
SELECT 
    report_date, total_orders, total_revenue, day_of_week,
    revenue_7d_avg, orders_7d_avg,
    ROUND(CASE WHEN revenue_7d_avg > 0 
        THEN ((total_revenue - revenue_7d_avg) / revenue_7d_avg) * 100
        ELSE 0 END, 2) AS pct_diff_from_avg,
    CASE 
        WHEN revenue_7d_avg > 0 AND ABS(total_revenue - revenue_7d_avg) / revenue_7d_avg > 0.30
        THEN CASE WHEN total_revenue > revenue_7d_avg THEN 'ABOVE_NORMAL' ELSE 'BELOW_NORMAL' END
        ELSE 'NORMAL'
    END AS anomaly_flag
FROM daily_with_avg
ORDER BY report_date;`,
	}
}

// InventoryStatus — Query 5: Stock levels and reorder recommendations
func InventoryStatus() Report {
	return Report{
		Name:         "Inventory Status Report",
		Description:  "Stock analysis with depletion estimates and reorder recommendations",
		HasDateRange: false,
		SQL: `
WITH sales_90d AS (
    SELECT 
        oi.product_id,
        SUM(oi.quantity) AS units_sold_90d,
        MAX(o.order_date) AS last_order_date
    FROM order_items oi
    INNER JOIN orders o ON oi.order_id = o.id
    WHERE o.status = 'completed'
      AND o.order_date >= CURRENT_DATE - INTERVAL '90 days'
    GROUP BY oi.product_id
),
inventory_analysis AS (
    SELECT 
        p.id AS product_id, p.name AS product_name, p.category,
        p.stock_quantity AS current_stock,
        COALESCE(s.units_sold_90d, 0) AS units_sold_90d,
        ROUND(COALESCE(s.units_sold_90d, 0)::DECIMAL / 90, 2) AS avg_daily_sales,
        s.last_order_date,
        CASE WHEN COALESCE(s.units_sold_90d, 0) > 0 
            THEN ROUND(p.stock_quantity::DECIMAL / (s.units_sold_90d::DECIMAL / 90), 1)
            ELSE NULL
        END AS days_until_stockout
    FROM products p
    LEFT JOIN sales_90d s ON p.id = s.product_id
    WHERE p.stock_quantity > 0 OR s.product_id IS NOT NULL
)
SELECT 
    product_name, category, current_stock, units_sold_90d,
    avg_daily_sales, last_order_date, days_until_stockout,
    CASE 
        WHEN units_sold_90d = 0 AND current_stock > 0 THEN 'Dead Stock'
        WHEN days_until_stockout IS NULL THEN 'No Stock'
        WHEN days_until_stockout < 7 THEN 'Critical'
        WHEN days_until_stockout <= 30 THEN 'Low'
        WHEN days_until_stockout <= 90 THEN 'Adequate'
        ELSE 'Overstocked'
    END AS stock_status,
    GREATEST(CEIL(45 * COALESCE(units_sold_90d::DECIMAL / 90, 0)) - current_stock, 0) AS reorder_quantity
FROM inventory_analysis
ORDER BY 
    CASE 
        WHEN units_sold_90d > 0 AND days_until_stockout < 7 THEN 1
        WHEN units_sold_90d > 0 AND days_until_stockout <= 30 THEN 2
        WHEN units_sold_90d > 0 AND days_until_stockout <= 90 THEN 3
        WHEN units_sold_90d = 0 AND current_stock > 0 THEN 4
        ELSE 5
    END, 
    days_until_stockout NULLS LAST;`,
	}
}

// DailySalesSummary is the query used by the API push feature
func DailySalesSummary() string {
	return `
SELECT 
    COALESCE(SUM(o.total_amount), 0) AS total_revenue,
    COUNT(o.id) AS total_orders,
    ROUND(COALESCE(AVG(o.total_amount), 0), 2) AS average_order_value,
    (
        SELECT p.category 
        FROM order_items oi
        INNER JOIN products p ON oi.product_id = p.id
        INNER JOIN orders o2 ON oi.order_id = o2.id
        WHERE o2.status = 'completed'
          AND o2.order_date::DATE = $1::DATE
        GROUP BY p.category
        ORDER BY SUM(oi.quantity * oi.unit_price) DESC
        LIMIT 1
    ) AS top_category
FROM orders o
WHERE o.status = 'completed'
  AND o.order_date::DATE = $1::DATE;`
}
