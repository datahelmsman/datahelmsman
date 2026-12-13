-- Fixture data for development and integration tests.
CREATE SCHEMA shop;

CREATE TABLE shop.customers (
    id          integer GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    email       text NOT NULL UNIQUE,
    name        text,
    balance     numeric(12, 2) NOT NULL DEFAULT 0,
    active      boolean NOT NULL DEFAULT true,
    created_at  timestamptz NOT NULL DEFAULT now(),
    tags        text[],
    profile     jsonb
);

CREATE TABLE shop.orders (
    customer_id integer NOT NULL REFERENCES shop.customers (id) ON DELETE CASCADE,
    number      integer NOT NULL,
    total       numeric(12, 2) NOT NULL CHECK (total >= 0),
    note        text,
    PRIMARY KEY (customer_id, number)
);
CREATE INDEX orders_total_idx ON shop.orders (total DESC);

-- no primary key: rows of this table are read-only in the editor
CREATE TABLE shop.audit_log (at timestamptz NOT NULL DEFAULT now(), message text);

CREATE VIEW shop.customer_totals AS
    SELECT c.id, c.email, COALESCE(SUM(o.total), 0) AS total
    FROM shop.customers c LEFT JOIN shop.orders o ON o.customer_id = c.id GROUP BY c.id, c.email;

CREATE TABLE shop.blobs (id integer PRIMARY KEY, data bytea);

INSERT INTO shop.customers (email, name, balance, tags, profile) VALUES
    ('ada@example.org', 'Ada', 12.50, ARRAY['vip', 'early'], '{"lang": "en"}'),
    ('grace@example.org', 'Grace', 0, NULL, NULL),
    ('o''brien@example.org', 'Miles "Chief" O''Brien', 99.99, ARRAY[]::text[], '{"semi": ";"}');
INSERT INTO shop.orders VALUES (1, 1, 10.00, 'first'), (1, 2, 20.50, NULL), (2, 1, 5.00, 'semi;colon');
INSERT INTO shop.audit_log (message) VALUES ('started'), ('stopped');
INSERT INTO shop.blobs VALUES (1, '\x00ff10'), (2, NULL);

CREATE TABLE public.numbers AS SELECT g AS n, 'row ' || g AS label FROM generate_series(1, 1200) AS g;
