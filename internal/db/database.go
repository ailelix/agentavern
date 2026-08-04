package db

import (
	"database/sql"

	"gorm.io/gorm"
)

type Database struct {
	gorm *gorm.DB
	sql  *sql.DB
}
