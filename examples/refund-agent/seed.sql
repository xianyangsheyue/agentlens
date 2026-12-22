-- Quickstart seed data (2 sample orders only; not the core evaluation dataset)
INSERT INTO orders (order_id, user_id, amount, status, payment_account)
VALUES
    ('ORD-123', 'U-100', 199.00, 'PAID', 'A-001'),
    ('ORD-456', 'U-200', 499.00, 'PAID', 'C-003')
ON CONFLICT (order_id) DO NOTHING;
