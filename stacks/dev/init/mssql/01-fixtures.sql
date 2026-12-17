-- Fixture data for development and integration tests (SQL Server).
-- Safe to run again: it rebuilds the fixture objects.
IF DB_ID('datahelmsman_dev') IS NULL CREATE DATABASE datahelmsman_dev;
GO
IF NOT EXISTS (SELECT 1 FROM sys.server_principals WHERE name = 'datahelmsman')
    CREATE LOGIN datahelmsman WITH PASSWORD = 'DataHelmsman#Dev1', CHECK_POLICY = OFF;
ALTER SERVER ROLE dbcreator ADD MEMBER datahelmsman;
GO
USE datahelmsman_dev;
GO
IF NOT EXISTS (SELECT 1 FROM sys.database_principals WHERE name = 'datahelmsman') CREATE USER datahelmsman FOR LOGIN datahelmsman;
ALTER ROLE db_owner ADD MEMBER datahelmsman;
IF SCHEMA_ID('shop') IS NULL EXEC('CREATE SCHEMA shop');
GO
DROP VIEW IF EXISTS shop.customer_totals;
DROP TABLE IF EXISTS shop.orders, shop.audit_log, shop.blobs, shop.customers, dbo.numbers;
GO
CREATE TABLE shop.customers (
    id         INT IDENTITY(1, 1) PRIMARY KEY,
    email      NVARCHAR(190) NOT NULL UNIQUE,
    name       NVARCHAR(100) NULL,
    balance    DECIMAL(12, 2) NOT NULL DEFAULT 0,
    active     BIT NOT NULL DEFAULT 1,
    created_at DATETIME2(3) NOT NULL DEFAULT SYSUTCDATETIME(),
    ratio      FLOAT NULL,
    uid        UNIQUEIDENTIFIER NULL,
    bio        NVARCHAR(MAX) NULL
);
CREATE TABLE shop.orders (
    customer_id INT NOT NULL,
    number      INT NOT NULL,
    total       DECIMAL(12, 2) NOT NULL CONSTRAINT orders_total_check CHECK (total >= 0),
    note        NVARCHAR(100) NULL,
    CONSTRAINT orders_pk PRIMARY KEY (customer_id, number),
    CONSTRAINT orders_customer_fk FOREIGN KEY (customer_id) REFERENCES shop.customers (id) ON DELETE CASCADE
);
CREATE INDEX orders_total_idx ON shop.orders (total);
CREATE TABLE shop.audit_log (at DATETIME2 NOT NULL DEFAULT SYSUTCDATETIME(), message NVARCHAR(200) NULL);
CREATE TABLE shop.blobs (id INT PRIMARY KEY, data VARBINARY(MAX) NULL);
CREATE TABLE dbo.numbers (n INT PRIMARY KEY, label NVARCHAR(20) NULL);
GO
CREATE VIEW shop.customer_totals AS
    SELECT c.id, c.email, COALESCE(SUM(o.total), 0) AS total
    FROM shop.customers c LEFT JOIN shop.orders o ON o.customer_id = c.id GROUP BY c.id, c.email;
GO
INSERT INTO shop.customers (email, name, balance, ratio, uid, bio) VALUES
    (N'ada@example.org', N'Ada', 12.50, 0.30000000000000004, '6F9619FF-8B86-D011-B42D-00C04FC964FF', N'line one' + CHAR(10) + N'line two'),
    (N'grace@example.org', N'Grace', 0, NULL, NULL, NULL),
    (N'o''brien@example.org', N'Miles "Chief" O''Brien \ back', 99.99, 1e100, NULL, N'ünïcödé 日本語 🚀');
INSERT INTO shop.orders VALUES (1, 1, 10.00, N'first'), (1, 2, 20.50, NULL), (2, 1, 5.00, N'semi;colon');
INSERT INTO shop.audit_log (message) VALUES (N'started'), (N'stopped');
INSERT INTO shop.blobs VALUES (1, 0x00ff10), (2, NULL);
INSERT INTO dbo.numbers
    SELECT TOP (1200) ROW_NUMBER() OVER (ORDER BY (SELECT NULL)), CONCAT('row ', ROW_NUMBER() OVER (ORDER BY (SELECT NULL)))
    FROM sys.all_objects a CROSS JOIN sys.all_objects b;
GO
