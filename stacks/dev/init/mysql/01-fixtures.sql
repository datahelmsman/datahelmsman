-- Fixture data for development and integration tests (MySQL and MariaDB).
-- The application user needs rights on every database it should manage.
CREATE DATABASE shop;
GRANT ALL PRIVILEGES ON shop.* TO 'datahelmsman'@'%';
GRANT ALL PRIVILEGES ON `datahelmsman\_%`.* TO 'datahelmsman'@'%';
-- Staging and set-aside databases of a table copy.
GRANT ALL PRIVILEGES ON `dhm\_%`.* TO 'datahelmsman'@'%';
GRANT CREATE, DROP ON *.* TO 'datahelmsman'@'%';

USE shop;
CREATE TABLE customers (
    id         INT AUTO_INCREMENT PRIMARY KEY,
    email      VARCHAR(190) NOT NULL UNIQUE,
    name       VARCHAR(100),
    balance    DECIMAL(12, 2) NOT NULL DEFAULT 0,
    active     BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    ratio      DOUBLE,
    profile    JSON,
    bio        TEXT
) ENGINE = InnoDB;

CREATE TABLE orders (
    customer_id INT NOT NULL,
    number      INT NOT NULL,
    total       DECIMAL(12, 2) NOT NULL,
    note        VARCHAR(100),
    PRIMARY KEY (customer_id, number),
    KEY orders_total_idx (total),
    CONSTRAINT orders_customer_fk FOREIGN KEY (customer_id) REFERENCES customers (id) ON DELETE CASCADE
) ENGINE = InnoDB;

CREATE TABLE audit_log (at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP, message VARCHAR(200)) ENGINE = InnoDB;
CREATE TABLE blobs (id INT PRIMARY KEY, data BLOB) ENGINE = InnoDB;
CREATE VIEW customer_totals AS
    SELECT c.id, c.email, COALESCE(SUM(o.total), 0) AS total
    FROM customers c LEFT JOIN orders o ON o.customer_id = c.id GROUP BY c.id, c.email;

INSERT INTO customers (email, name, balance, ratio, profile, bio) VALUES
    ('ada@example.org', 'Ada', 12.50, 0.30000000000000004, '{"lang": "en"}', 'line one\nline two'),
    ('grace@example.org', 'Grace', 0, NULL, NULL, NULL),
    ('o''brien@example.org', 'Miles "Chief" O''Brien \\ back', 99.99, 1e100, '{"semi": ";"}', 'ünïcödé 日本語 🚀');
INSERT INTO orders VALUES (1, 1, 10.00, 'first'), (1, 2, 20.50, NULL), (2, 1, 5.00, 'semi;colon');
INSERT INTO audit_log (message) VALUES ('started'), ('stopped');
INSERT INTO blobs VALUES (1, 0x00ff10), (2, NULL);

CREATE TABLE numbers (n INT PRIMARY KEY, label VARCHAR(20));
CREATE TABLE digits (d INT PRIMARY KEY);
INSERT INTO digits VALUES (0), (1), (2), (3), (4), (5), (6), (7), (8), (9);
INSERT INTO numbers
    SELECT n, CONCAT('row ', n)
    FROM (SELECT a.d + 10 * b.d + 100 * c.d + 1000 * e.d + 1 AS n FROM digits a, digits b, digits c, digits e) x
    WHERE n <= 1200;
DROP TABLE digits;
