package snippet

import "fmt"

// SQLSpec is a table query. Statement is the complete SELECT, already quoted
// for the engine.
type SQLSpec struct {
	// Kind is the engine: postgres, mysql, mariadb, mssql or sqlite.
	Kind      string
	Statement string
}

// engine holds what differs between the supported databases.
type engine struct {
	// goImport and goDriver name the database/sql driver; goDSN shows the
	// connection string format.
	goImport, goDriver, goDSN string
	// pyImport and pyConnect create a DB-API connection.
	pyInstall, pyImport, pyConnect string
	// javaURL is a JDBC URL example, javaDependency its Maven artifact.
	javaURL, javaDependency string
	// phpDSN is a PDO DSN example, phpExtension the PHP extension.
	phpDSN, phpExtension string
	// nodePackage is the npm package; nodeImport and nodeRun are the typed
	// and untyped forms of the code that fetches rows.
	nodePackage string
}

var engines = map[string]engine{
	"postgres": {
		goImport: "github.com/jackc/pgx/v5/stdlib", goDriver: "pgx", goDSN: "postgres://user:password@host:5432/dbname",
		pyInstall: "psycopg[binary]", pyImport: "import psycopg", pyConnect: `psycopg.connect(os.environ["DATABASE_URL"])`,
		javaURL: "jdbc:postgresql://host:5432/dbname", javaDependency: "org.postgresql:postgresql",
		phpDSN: "pgsql:host=host;port=5432;dbname=dbname", phpExtension: "pdo_pgsql",
		nodePackage: "pg",
	},
	"mysql": {
		goImport: "github.com/go-sql-driver/mysql", goDriver: "mysql", goDSN: "user:password@tcp(host:3306)/dbname",
		pyInstall: "pymysql", pyImport: "import pymysql", pyConnect: `pymysql.connect(host=os.environ["DB_HOST"], user=os.environ["DB_USER"], password=os.environ["DB_PASSWORD"], database=os.environ["DB_NAME"])`,
		javaURL: "jdbc:mysql://host:3306/dbname", javaDependency: "com.mysql:mysql-connector-j",
		phpDSN: "mysql:host=host;port=3306;dbname=dbname;charset=utf8mb4", phpExtension: "pdo_mysql",
		nodePackage: "mysql2",
	},
	"mssql": {
		goImport: "github.com/microsoft/go-mssqldb", goDriver: "sqlserver", goDSN: "sqlserver://user:password@host:1433?database=dbname",
		pyInstall: "pymssql", pyImport: "import pymssql", pyConnect: `pymssql.connect(server=os.environ["DB_HOST"], user=os.environ["DB_USER"], password=os.environ["DB_PASSWORD"], database=os.environ["DB_NAME"])`,
		javaURL: "jdbc:sqlserver://host:1433;databaseName=dbname;encrypt=true", javaDependency: "com.microsoft.sqlserver:mssql-jdbc",
		phpDSN: "sqlsrv:Server=host,1433;Database=dbname", phpExtension: "pdo_sqlsrv",
		nodePackage: "mssql",
	},
	"sqlite": {
		goImport: "modernc.org/sqlite", goDriver: "sqlite", goDSN: "file:/path/to/app.db",
		pyInstall: "", pyImport: "import sqlite3", pyConnect: `sqlite3.connect(os.environ["DATABASE_PATH"])`,
		javaURL: "jdbc:sqlite:/path/to/app.db", javaDependency: "org.xerial:sqlite-jdbc",
		phpDSN: "sqlite:/path/to/app.db", phpExtension: "pdo_sqlite",
		nodePackage: "better-sqlite3",
	},
}

func lookupEngine(kind string) (engine, bool) {
	if kind == "mariadb" {
		kind = "mysql"
	}
	found, ok := engines[kind]
	return found, ok
}

// SQL renders the statement as a program in the given language; ok is false
// for an unknown language or engine.
func SQL(language string, spec SQLSpec) (code string, ok bool) {
	db, known := lookupEngine(spec.Kind)
	if !known {
		return "", false
	}
	switch language {
	case Go:
		return sqlGo(db, spec), true
	case Java:
		return sqlJava(db, spec), true
	case Python:
		return sqlPython(db, spec), true
	case PHP:
		return sqlPHP(db, spec), true
	case TypeScript:
		return sqlNode(spec, db, true), true
	case JavaScript:
		return sqlNode(spec, db, false), true
	}
	return "", false
}

func sqlGo(db engine, spec SQLSpec) string {
	w := &writer{}
	w.line("// go get %s", db.goImport)
	w.line("package main").line("")
	w.line("import (").line("\t\"context\"").line("\t\"database/sql\"").line("\t\"fmt\"").line("\t\"log\"").line("\t\"os\"").line("")
	w.line("\t_ \"%s\"", db.goImport).line(")").line("")
	w.line("func main() {")
	w.line("\tctx := context.Background()")
	w.line("\t// DATABASE_URL looks like %s", db.goDSN)
	w.line("\tdb, err := sql.Open(%s, os.Getenv(\"DATABASE_URL\"))", goQuote(db.goDriver))
	w.line("\tif err != nil {").line("\t\tlog.Fatal(err)").line("\t}")
	w.line("\tdefer func() { _ = db.Close() }()").line("")
	w.line("\trows, err := db.QueryContext(ctx, %s)", goQuote(spec.Statement))
	w.line("\tif err != nil {").line("\t\tlog.Fatal(err)").line("\t}")
	w.line("\tdefer func() { _ = rows.Close() }()").line("")
	w.line("\tcolumns, err := rows.Columns()")
	w.line("\tif err != nil {").line("\t\tlog.Fatal(err)").line("\t}")
	w.line("\tfor rows.Next() {")
	w.line("\t\tvalues := make([]any, len(columns))")
	w.line("\t\tpointers := make([]any, len(columns))")
	w.line("\t\tfor index := range values {").line("\t\t\tpointers[index] = &values[index]").line("\t\t}")
	w.line("\t\tif err := rows.Scan(pointers...); err != nil {").line("\t\t\tlog.Fatal(err)").line("\t\t}")
	w.line("\t\tfor index, column := range columns {").line("%s", "\t\t\tfmt.Printf(\"%s=%v \", column, values[index])").line("\t\t}")
	w.line("\t\tfmt.Println()").line("\t}")
	w.line("\tif err := rows.Err(); err != nil {").line("\t\tlog.Fatal(err)").line("\t}")
	w.line("}")
	return w.String()
}

func sqlPython(db engine, spec SQLSpec) string {
	w := &writer{}
	if db.pyInstall != "" {
		w.line("# pip install %s", db.pyInstall)
	}
	w.line("import os")
	w.line("%s", db.pyImport).line("")
	if db.pyInstall != "" && spec.Kind == "postgres" {
		w.line("# DATABASE_URL looks like %s", db.goDSN)
	} else if spec.Kind != "sqlite" {
		w.line("# DB_HOST, DB_USER, DB_PASSWORD and DB_NAME come from the environment")
	}
	w.line("connection = %s", db.pyConnect)
	w.line("try:")
	w.line("    cursor = connection.cursor()")
	w.line("    cursor.execute(%s)", jsonQuote(spec.Statement))
	w.line("    columns = [column[0] for column in cursor.description]")
	w.line("    for row in cursor.fetchall():")
	w.line("        print(dict(zip(columns, row)))")
	w.line("finally:")
	w.line("    connection.close()")
	return w.String()
}

func sqlJava(db engine, spec SQLSpec) string {
	w := &writer{}
	w.line("// Maven: %s", db.javaDependency)
	w.line("import java.sql.Connection;").line("import java.sql.DriverManager;").line("import java.sql.ResultSet;")
	w.line("import java.sql.ResultSetMetaData;").line("import java.sql.SQLException;").line("import java.sql.Statement;").line("")
	w.line("public class Query {")
	w.line("    public static void main(String[] args) throws SQLException {")
	w.line("        // DATABASE_URL looks like %s", db.javaURL)
	w.line("        String url = System.getenv(\"DATABASE_URL\");")
	w.line("        try (Connection connection = DriverManager.getConnection(url, System.getenv(\"DATABASE_USER\"), System.getenv(\"DATABASE_PASSWORD\"));")
	w.line("             Statement statement = connection.createStatement();")
	w.line("             ResultSet rows = statement.executeQuery(%s)) {", jsonQuote(spec.Statement))
	w.line("            ResultSetMetaData meta = rows.getMetaData();")
	w.line("            while (rows.next()) {")
	w.line("                StringBuilder line = new StringBuilder();")
	w.line("                for (int i = 1; i <= meta.getColumnCount(); i++) {")
	w.line("                    line.append(meta.getColumnLabel(i)).append('=').append(rows.getObject(i)).append(' ');")
	w.line("                }")
	w.line("                System.out.println(line);")
	w.line("            }")
	w.line("        }").line("    }").line("}")
	return w.String()
}

func sqlPHP(db engine, spec SQLSpec) string {
	w := &writer{}
	w.line("<?php")
	w.line("// requires the %s extension", db.phpExtension)
	w.line("// DATABASE_DSN looks like %s", db.phpDSN)
	w.line("$pdo = new PDO(getenv('DATABASE_DSN'), getenv('DATABASE_USER') ?: null, getenv('DATABASE_PASSWORD') ?: null, [")
	w.line("    PDO::ATTR_ERRMODE => PDO::ERRMODE_EXCEPTION,").line("]);").line("")
	w.line("foreach ($pdo->query(%s, PDO::FETCH_ASSOC) as $row) {", phpQuote(spec.Statement))
	w.line("    print_r($row);").line("}")
	return w.String()
}

func sqlNode(spec SQLSpec, db engine, typed bool) string {
	w := &writer{}
	w.line("// npm install %s", db.nodePackage)
	query := jsonQuote(spec.Statement)
	bang := ""
	if typed {
		bang = "!"
	}
	var body []string
	switch db.nodePackage {
	case "pg":
		if typed {
			w.line("import { Client } from \"pg\";")
		} else {
			w.line("const { Client } = require(\"pg\");")
		}
		body = []string{
			fmt.Sprintf("const client = new Client({ connectionString: process.env.DATABASE_URL%s });", bang),
			"await client.connect();",
			"try {",
			fmt.Sprintf("  const result = await client.query(%s);", query),
			"  console.table(result.rows);",
			"} finally {",
			"  await client.end();",
			"}",
		}
	case "mysql2":
		if typed {
			w.line("import mysql from \"mysql2/promise\";")
		} else {
			w.line("const mysql = require(\"mysql2/promise\");")
		}
		body = []string{
			fmt.Sprintf("const connection = await mysql.createConnection(process.env.DATABASE_URL%s);", bang),
			"try {",
			fmt.Sprintf("  const [rows] = await connection.query(%s);", query),
			"  console.table(rows);",
			"} finally {",
			"  await connection.end();",
			"}",
		}
	case "mssql":
		if typed {
			w.line("import sql from \"mssql\";")
		} else {
			w.line("const sql = require(\"mssql\");")
		}
		body = []string{
			fmt.Sprintf("await sql.connect(process.env.DATABASE_URL%s);", bang),
			"try {",
			fmt.Sprintf("  const result = await sql.query(%s);", query),
			"  console.table(result.recordset);",
			"} finally {",
			"  await sql.close();",
			"}",
		}
	default: // better-sqlite3
		if typed {
			w.line("import Database from \"better-sqlite3\";")
		} else {
			w.line("const Database = require(\"better-sqlite3\");")
		}
		body = []string{
			fmt.Sprintf("const db = new Database(process.env.DATABASE_PATH%s, { readonly: true });", bang),
			fmt.Sprintf("console.table(db.prepare(%s).all());", query),
			"db.close();",
		}
	}
	w.line("")
	if spec.Kind != "sqlite" {
		w.line("// DATABASE_URL looks like %s", map[string]string{
			"pg": "postgres://user:password@host:5432/dbname", "mysql2": "mysql://user:password@host:3306/dbname",
			"mssql": "Server=host,1433;Database=dbname;User Id=user;Password=password;Encrypt=true",
		}[db.nodePackage])
	}
	w.line("async function main() {")
	for _, line := range body {
		w.line("  %s", line)
	}
	w.line("}").line("")
	w.line("main().catch((error) => {").line("  console.error(error);").line("  process.exit(1);").line("});")
	return w.String()
}
