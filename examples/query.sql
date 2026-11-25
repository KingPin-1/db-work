WITH selected AS (
  SELECT id FROM public.orders WHERE id = $1
)
SELECT o.id AS order_id, i.id AS item_id
FROM selected o LEFT JOIN public.order_items i ON i.order_id = o.id
ORDER BY o.id, i.id
