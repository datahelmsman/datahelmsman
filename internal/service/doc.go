// Package service holds the application use-cases. It owns the pool of MongoDB
// clients, one per saved connection, and exposes narrow operations to the web
// layer so that package never imports the driver.
package service
