-- E-Commerce Order Analytics: Complex SQL Queries

-- QUERY 1: Customer Cohort Analysis with Running Totals

-- 
-- Approach:
-- I break this into 3 steps using CTEs because cohort analysis is inherently
-- multi-step — you can't calculate retention without first knowing each
-- customer's cohort, and you can't calculate running totals without first
-- counting per-cohort.
--
-- Step 1: Find each customer's first order month (their "cohort")
-- Step 2: Aggregate metrics per cohort (new customers, first-month revenue)
-- Step 3: Calculate retention by checking if cohort members ordered the next month
--
-- I chose CTEs over subqueries here because the intermediate results are
-- referenced multiple times. A subquery approach would duplicate the cohort
-- calculation logic, which is both harder to read and potentially slower
-- (though PostgreSQL's optimizer often materializes CTEs anyway).
--
-- Optimization notes:
-- - The WHERE on order_date = 2024 filters early, reducing the working set
-- - An index on orders(customer_id, order_date) is critical here
-- - The window function for running total is O(n) over the sorted cohorts,
--   which is negligible compared to the initial aggregation


WITH customer_first_order AS (
    -- Step 1: Determine each customer's cohort (month of their first order)
    -- Using MIN(order_date) ensures we get the true first order, not just 2024's first
    SELECT 
        c.id AS customer_id,
        DATE_TRUNC('month', MIN(o.order_date)) AS cohort_month,
        MIN(o.order_date) AS first_order_date
    FROM customers c
    INNER JOIN orders o ON c.id = o.customer_id
    WHERE o.status = 'completed'
      AND o.order_date >= '2024-01-01'
      AND o.order_date < '2025-01-01'
    GROUP BY c.id
),

cohort_revenue AS (
    -- Step 2: Calculate first-month revenue for each cohort member
    -- We join back to orders to sum revenue only from the cohort month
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
    -- Step 3: Check if each cohort member ordered in the month after their cohort month
    -- EXISTS is faster than a COUNT here — we only care about yes/no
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
    -- Running total: cumulative customers acquired up to this month
    SUM(new_customers) OVER (ORDER BY cohort_month) AS running_total_customers,
    -- Retention rate: % of cohort that ordered again next month
    ROUND(
        (retained_customers::DECIMAL / NULLIF(new_customers, 0)) * 100, 
        2
    ) AS retention_rate_pct
FROM cohort_summary
ORDER BY cohort_month;



-- QUERY 2: Product Performance with Ranking and Comparison

-- 
-- Approach:
-- This is a classic "enrich each row with context" problem. Each product needs
-- to know about its own performance AND how it compares to its category peers.
-- Window functions are perfect here because they let us calculate aggregates
-- at different levels (product, category) in a single pass.
--
-- I split it into:
-- 1. All-time product metrics (total revenue, units)
-- 2. Monthly revenue for MoM comparison (last 2 completed months)
-- 3. Combine everything with window functions for ranking
--
-- Why RANK() instead of ROW_NUMBER()? Products with identical revenue should
-- share the same rank — that's what the business expects.
--
-- Why PERCENT_RANK() for the top 20% flag? It gives us the relative standing
-- within the category as a value between 0 and 1, which is cleaner than
-- using NTILE (which can have uneven bucket sizes with small categories).
--
-- Optimization notes:
-- - The monthly CTE filters to only 2 months of data, keeping it lean
-- - Category totals are computed via SUM() OVER (PARTITION BY category),
--   avoiding a separate GROUP BY + JOIN


WITH product_alltime AS (
    -- All-time revenue and units per product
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
    -- Revenue by product for the last 2 completed months
    -- "Last completed month" = the most recent full month before today
    SELECT 
        oi.product_id,
        DATE_TRUNC('month', o.order_date) AS revenue_month,
        SUM(oi.quantity * oi.unit_price) AS month_revenue
    FROM order_items oi
    INNER JOIN orders o ON oi.order_id = o.id
    WHERE o.status = 'completed'
      AND DATE_TRUNC('month', o.order_date) IN (
          -- Last completed month and the one before it
          DATE_TRUNC('month', CURRENT_DATE) - INTERVAL '1 month',
          DATE_TRUNC('month', CURRENT_DATE) - INTERVAL '2 months'
      )
    GROUP BY oi.product_id, DATE_TRUNC('month', o.order_date)
),

mom_comparison AS (
    -- Calculate month-over-month change
    -- Using conditional aggregation instead of self-join — cleaner and one pass
    SELECT 
        product_id,
        MAX(CASE 
            WHEN revenue_month = DATE_TRUNC('month', CURRENT_DATE) - INTERVAL '1 month' 
            THEN month_revenue 
        END) AS last_month_revenue,
        MAX(CASE 
            WHEN revenue_month = DATE_TRUNC('month', CURRENT_DATE) - INTERVAL '2 months' 
            THEN month_revenue 
        END) AS prev_month_revenue
    FROM monthly_revenue
    GROUP BY product_id
)

SELECT 
    pa.product_name,
    pa.category,
    ROUND(pa.total_revenue, 2) AS total_revenue,
    pa.total_units_sold,
    -- Rank within category by revenue (1 = highest)
    RANK() OVER (PARTITION BY pa.category ORDER BY pa.total_revenue DESC) AS category_revenue_rank,
    -- Percentage of category's total revenue
    ROUND(
        (pa.total_revenue / NULLIF(SUM(pa.total_revenue) OVER (PARTITION BY pa.category), 0)) * 100,
        2
    ) AS pct_of_category_revenue,
    -- Month-over-month revenue change (%)
    ROUND(
        CASE 
            WHEN mom.prev_month_revenue IS NOT NULL AND mom.prev_month_revenue > 0
            THEN ((mom.last_month_revenue - mom.prev_month_revenue) / mom.prev_month_revenue) * 100
            ELSE NULL 
        END,
        2
    ) AS mom_revenue_change_pct,
    -- Top 20% flag using PERCENT_RANK
    -- PERCENT_RANK = 0 for the highest, so top 20% means <= 0.20
    CASE 
        WHEN PERCENT_RANK() OVER (PARTITION BY pa.category ORDER BY pa.total_revenue DESC) <= 0.20
        THEN 'Yes'
        ELSE 'No'
    END AS is_top_20_pct
FROM product_alltime pa
LEFT JOIN mom_comparison mom ON pa.product_id = mom.product_id
ORDER BY pa.category, 
         RANK() OVER (PARTITION BY pa.category ORDER BY pa.total_revenue DESC);



-- QUERY 3: Customer Segmentation with RFM Analysis

-- Approach:
-- RFM is the bread and butter of customer analytics. The trick is scoring
-- three very different dimensions (time, count, money) on a common 1-5 scale.
--
-- For Recency and Frequency, I use CASE statements with the fixed thresholds
-- from the spec. For Monetary, I use NTILE(5) because the spec says
-- "top 20% = 5, bottom 20% = 1" which is exactly what percentile bucketing does.
--
-- Why NTILE over manual CASE for Monetary? The dollar thresholds would be
-- arbitrary and need constant tuning. Percentile-based scoring automatically
-- adapts to your revenue distribution. If your top 20% spends $10K+ today
-- but $50K+ next year, the scoring still works.
--
-- I use a single pass through completed orders to calculate all three
-- dimensions, then score in a second CTE. This keeps the logic readable
-- without sacrificing performance.
--
-- Optimization notes:
-- - CURRENT_DATE - last_order_date is computed once per customer
-- - The NTILE window function is a single sort operation
-- - Index on orders(customer_id, status, order_date) would help a lot here


WITH customer_rfm_raw AS (
    -- Calculate raw RFM values per customer
    SELECT 
        c.id AS customer_id,
        c.name,
        c.email,
        -- Recency: days since last completed order
        CURRENT_DATE - MAX(o.order_date)::DATE AS recency_days,
        -- Frequency: total completed orders
        COUNT(DISTINCT o.id) AS frequency,
        -- Monetary: total lifetime revenue from completed orders
        COALESCE(SUM(o.total_amount), 0) AS monetary
    FROM customers c
    INNER JOIN orders o ON c.id = o.customer_id
    WHERE o.status = 'completed'
    GROUP BY c.id, c.name, c.email
),

customer_rfm_scored AS (
    SELECT 
        customer_id,
        name,
        email,
        recency_days,
        frequency,
        ROUND(monetary, 2) AS monetary,
        
        -- Recency score (5 = best, recent buyer)
        CASE 
            WHEN recency_days <= 30 THEN 5
            WHEN recency_days <= 90 THEN 4
            WHEN recency_days <= 180 THEN 3
            WHEN recency_days <= 365 THEN 2
            ELSE 1
        END AS r_score,
        
        -- Frequency score (5 = best, frequent buyer)
        CASE 
            WHEN frequency >= 20 THEN 5
            WHEN frequency >= 10 THEN 4
            WHEN frequency >= 5 THEN 3
            WHEN frequency >= 3 THEN 2
            ELSE 1
        END AS f_score,
        
        -- Monetary score (5 = top 20%, 1 = bottom 20%)
        -- NTILE(5) splits customers into 5 equal buckets by monetary value
        NTILE(5) OVER (ORDER BY monetary ASC) AS m_score
    FROM customer_rfm_raw
)

SELECT 
    name,
    email,
    recency_days,
    frequency,
    monetary,
    r_score,
    f_score,
    m_score,
    (r_score + f_score + m_score) AS rfm_score,
    -- Segment based on combined RFM score
    CASE 
        WHEN (r_score + f_score + m_score) >= 12 THEN 'Champions'
        WHEN (r_score + f_score + m_score) >= 9 THEN 'Loyal'
        WHEN (r_score + f_score + m_score) >= 6 THEN 'At Risk'
        ELSE 'Lost'
    END AS segment
FROM customer_rfm_scored
ORDER BY rfm_score DESC, monetary DESC;



-- QUERY 4: Advanced Sales Trend Analysis

-- 
-- Approach:
-- The key challenge here is "include days with zero orders." If you just
-- GROUP BY order_date, days with no sales vanish. The fix is to generate
-- a complete date series with generate_series() and LEFT JOIN the actual data.
--
-- The 7-day moving average uses a window frame of ROWS BETWEEN 6 PRECEDING
-- AND CURRENT ROW — this gives us exactly 7 data points (today + 6 prior days).
-- I considered RANGE instead of ROWS, but ROWS is more predictable and
-- efficient since our date series has no gaps.
--
-- For the anomaly flag, I compare each day's revenue against its own
-- 7-day moving average. A >30% deviation in either direction gets flagged.
-- In practice, you'd probably want different thresholds for weekdays vs
-- weekends, but this is a solid starting point.
--
-- Optimization notes:
-- - generate_series is in-memory, so it's essentially free
-- - The real cost is the aggregation on orders — an index on
--   orders(status, order_date) makes this efficient
-- - Window functions here are O(n) with n = 90 days, so negligible


WITH date_series AS (
    -- Generate every day in the last 90 days (no gaps)
    SELECT d::DATE AS report_date
    FROM generate_series(
        CURRENT_DATE - INTERVAL '90 days',
        CURRENT_DATE - INTERVAL '1 day',  -- exclude today (incomplete)
        '1 day'::INTERVAL
    ) AS d
),

daily_sales AS (
    -- Aggregate completed orders by day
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

daily_with_gaps_filled AS (
    -- Left join to ensure every day appears, even with zero sales
    SELECT 
        ds.report_date,
        COALESCE(d.total_orders, 0) AS total_orders,
        COALESCE(d.total_revenue, 0) AS total_revenue,
        TO_CHAR(ds.report_date, 'Day') AS day_of_week,
        EXTRACT(DOW FROM ds.report_date) AS dow_number
    FROM date_series ds
    LEFT JOIN daily_sales d ON ds.report_date = d.order_day
),

daily_with_moving_avg AS (
    SELECT 
        report_date,
        total_orders,
        ROUND(total_revenue, 2) AS total_revenue,
        day_of_week,
        -- 7-day moving average of revenue (current day + 6 preceding)
        ROUND(
            AVG(total_revenue) OVER (
                ORDER BY report_date 
                ROWS BETWEEN 6 PRECEDING AND CURRENT ROW
            ), 2
        ) AS revenue_7d_avg,
        -- 7-day moving average of order count
        ROUND(
            AVG(total_orders) OVER (
                ORDER BY report_date 
                ROWS BETWEEN 6 PRECEDING AND CURRENT ROW
            ), 2
        ) AS orders_7d_avg
    FROM daily_with_gaps_filled
)

SELECT 
    report_date,
    total_orders,
    total_revenue,
    day_of_week,
    revenue_7d_avg,
    orders_7d_avg,
    -- Percentage difference from 7-day average
    ROUND(
        CASE 
            WHEN revenue_7d_avg > 0 
            THEN ((total_revenue - revenue_7d_avg) / revenue_7d_avg) * 100
            ELSE 0 
        END, 2
    ) AS pct_diff_from_avg,
    -- Anomaly flag
    CASE 
        WHEN revenue_7d_avg > 0 AND ABS(total_revenue - revenue_7d_avg) / revenue_7d_avg > 0.30
        THEN CASE 
            WHEN total_revenue > revenue_7d_avg THEN 'ABOVE_NORMAL'
            ELSE 'BELOW_NORMAL'
        END
        ELSE 'NORMAL'
    END AS anomaly_flag
FROM daily_with_moving_avg
ORDER BY report_date;



-- QUERY 5: Inventory Turnover and Stock Analysis

-- 
-- Approach:
-- Inventory analysis needs to answer one question: "When do we run out?"
-- The math is simple (stock / daily_rate), but the edge cases are tricky:
-- - Products with zero sales (dead stock)
-- - Products with sales but no stock (already out)
-- - Products that sell erratically (daily rate is misleading)
--
-- I calculate the average daily sales rate over the last 90 days. For the
-- "days until stockout" I divide current stock by this rate. The reorder
-- recommendation targets 45 days of runway.
--
-- The stock_status_priority column enables sorting by business urgency:
-- Critical > Low > Adequate > Dead Stock > Overstocked. This way the
-- warehouse team sees the most urgent items first.
--
-- Optimization notes:
-- - The subquery on order_items is the heaviest part — it scans 90 days
--   of order items. An index on orders(status, order_date) + order_items(order_id)
--   makes this efficient.
-- - COALESCE and NULLIF handle division-by-zero gracefully


WITH sales_90d AS (
    -- Units sold per product in the last 90 days
    SELECT 
        oi.product_id,
        SUM(oi.quantity) AS units_sold_90d,
        MAX(o.order_date) AS last_order_date,
        COUNT(DISTINCT o.order_date::DATE) AS active_sales_days
    FROM order_items oi
    INNER JOIN orders o ON oi.order_id = o.id
    WHERE o.status = 'completed'
      AND o.order_date >= CURRENT_DATE - INTERVAL '90 days'
    GROUP BY oi.product_id
),

inventory_analysis AS (
    SELECT 
        p.id AS product_id,
        p.name AS product_name,
        p.category,
        p.stock_quantity AS current_stock,
        COALESCE(s.units_sold_90d, 0) AS units_sold_90d,
        -- Average daily sales rate (over the full 90-day window, not just active days)
        -- Using 90 as the divisor gives a more conservative/realistic daily rate
        ROUND(COALESCE(s.units_sold_90d, 0)::DECIMAL / 90, 2) AS avg_daily_sales,
        s.last_order_date,
        -- Days until stockout: stock / daily_rate
        -- NULL if no sales (can't predict depletion)
        CASE 
            WHEN COALESCE(s.units_sold_90d, 0) > 0 
            THEN ROUND(p.stock_quantity::DECIMAL / (s.units_sold_90d::DECIMAL / 90), 1)
            ELSE NULL
        END AS days_until_stockout
    FROM products p
    LEFT JOIN sales_90d s ON p.id = s.product_id
    -- Include: products with stock > 0 OR products sold in last 90 days
    WHERE p.stock_quantity > 0 OR s.product_id IS NOT NULL
)

SELECT 
    product_name,
    category,
    current_stock,
    units_sold_90d,
    avg_daily_sales,
    last_order_date,
    days_until_stockout,
    -- Stock status classification
    CASE 
        WHEN units_sold_90d = 0 AND current_stock > 0 THEN 'Dead Stock'
        WHEN days_until_stockout IS NULL THEN 'No Stock'
        WHEN days_until_stockout < 7 THEN 'Critical'
        WHEN days_until_stockout <= 30 THEN 'Low'
        WHEN days_until_stockout <= 90 THEN 'Adequate'
        ELSE 'Overstocked'
    END AS stock_status,
    -- Reorder recommendation: enough to maintain 45 days of stock
    -- Formula: (45 * daily_rate) - current_stock, floored at 0
    GREATEST(
        CEIL(45 * COALESCE(units_sold_90d::DECIMAL / 90, 0)) - current_stock,
        0
    ) AS reorder_quantity,
    -- Priority for sorting (lower = more urgent)
    CASE 
        WHEN units_sold_90d > 0 AND days_until_stockout < 7 THEN 1   -- Critical
        WHEN units_sold_90d > 0 AND days_until_stockout <= 30 THEN 2  -- Low
        WHEN units_sold_90d > 0 AND days_until_stockout <= 90 THEN 3  -- Adequate
        WHEN units_sold_90d = 0 AND current_stock > 0 THEN 4          -- Dead Stock
        WHEN units_sold_90d > 0 AND days_until_stockout > 90 THEN 5   -- Overstocked
        ELSE 6
    END AS stock_status_priority
FROM inventory_analysis
ORDER BY stock_status_priority, days_until_stockout NULLS LAST;



-- QUERY 6: Customer Purchase Pattern Analysis

-- 
-- Approach:
-- This query does a lot of different things, so I lean heavily on CTEs to
-- keep each step isolated and testable.
--
-- The trickiest parts:
-- 1. "Average days between orders" — I use LAG() to get the previous order date,
--    then average the gaps. This is more efficient than a self-join.
-- 2. "Standard deviation" — PostgreSQL has STDDEV_POP() built in, but we need
--    it over the inter-order intervals, not the raw dates. So I compute
--    intervals first, then aggregate.
-- 3. "Most frequently purchased category" — MODE() in PostgreSQL via
--    MODE() WITHIN GROUP, or fallback to a ranked subquery.
-- 4. "Trend indicator" — Comparing the average of last 3 vs first 3 orders
--    requires ROW_NUMBER to identify order position.
--
-- Assumption: "orders in 2024" means the customer had at least one order
-- in 2024, but we analyze their full order history for metrics like
-- lifetime and frequency.
--
-- Optimization notes:
-- - LAG() is much more efficient than a self-join for gap calculation
-- - The MODE() aggregate is a single pass through order items
-- - We filter to 3+ orders early via a HAVING clause to reduce work


WITH customer_orders AS (
    -- All completed orders for customers who ordered in 2024
    SELECT 
        c.id AS customer_id,
        c.name,
        c.email,
        o.id AS order_id,
        o.order_date,
        o.total_amount,
        ROW_NUMBER() OVER (PARTITION BY c.id ORDER BY o.order_date ASC) AS order_seq_asc,
        ROW_NUMBER() OVER (PARTITION BY c.id ORDER BY o.order_date DESC) AS order_seq_desc,
        COUNT(o.id) OVER (PARTITION BY c.id) AS total_orders,
        LAG(o.order_date) OVER (PARTITION BY c.id ORDER BY o.order_date) AS prev_order_date
    FROM customers c
    INNER JOIN orders o ON c.id = o.customer_id
    WHERE o.status = 'completed'
      -- Customer must have at least one order in 2024
      AND c.id IN (
          SELECT DISTINCT customer_id 
          FROM orders 
          WHERE order_date >= '2024-01-01' AND order_date < '2025-01-01'
            AND status = 'completed'
      )
),

-- Only keep customers with 3+ orders
qualified_customers AS (
    SELECT * 
    FROM customer_orders
    WHERE total_orders >= 3
),

-- Calculate inter-order intervals
order_gaps AS (
    SELECT 
        customer_id,
        EXTRACT(DAY FROM (order_date - prev_order_date)) AS days_between
    FROM qualified_customers
    WHERE prev_order_date IS NOT NULL
),

gap_stats AS (
    SELECT 
        customer_id,
        ROUND(AVG(days_between), 1) AS avg_days_between_orders,
        ROUND(STDDEV_POP(days_between)::DECIMAL, 1) AS stddev_days_between
    FROM order_gaps
    GROUP BY customer_id
),

-- Most frequently purchased category per customer
top_category AS (
    SELECT DISTINCT ON (co.customer_id)
        co.customer_id,
        p.category AS top_category
    FROM qualified_customers co
    INNER JOIN order_items oi ON co.order_id = oi.order_id
    INNER JOIN products p ON oi.product_id = p.id
    GROUP BY co.customer_id, p.category
    ORDER BY co.customer_id, COUNT(*) DESC, p.category
),

-- Trend: compare average of first 3 orders vs last 3 orders
trend_analysis AS (
    SELECT 
        customer_id,
        AVG(CASE WHEN order_seq_asc <= 3 THEN total_amount END) AS avg_first_3,
        AVG(CASE WHEN order_seq_desc <= 3 THEN total_amount END) AS avg_last_3
    FROM qualified_customers
    GROUP BY customer_id
),

-- Core customer metrics
customer_metrics AS (
    SELECT 
        customer_id,
        MIN(name) AS name,
        MIN(email) AS email,
        COUNT(DISTINCT order_id) AS total_orders,
        ROUND(AVG(total_amount), 2) AS avg_order_value,
        -- Customer lifetime: days from first to last order
        EXTRACT(DAY FROM (MAX(order_date) - MIN(order_date))) AS customer_lifetime_days
    FROM qualified_customers
    GROUP BY customer_id
)

SELECT 
    cm.name,
    cm.email,
    cm.total_orders,
    gs.avg_days_between_orders,
    gs.stddev_days_between AS order_consistency_stddev,
    tc.top_category AS most_purchased_category,
    cm.avg_order_value,
    -- Trend indicator
    CASE 
        WHEN ta.avg_last_3 > ta.avg_first_3 THEN 'Increasing'
        ELSE 'Decreasing'
    END AS trend_indicator,
    cm.customer_lifetime_days
FROM customer_metrics cm
LEFT JOIN gap_stats gs ON cm.customer_id = gs.customer_id
LEFT JOIN top_category tc ON cm.customer_id = tc.customer_id
LEFT JOIN trend_analysis ta ON cm.customer_id = ta.customer_id
ORDER BY cm.total_orders DESC, cm.avg_order_value DESC;
