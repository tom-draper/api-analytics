module github.com/tom-draper/api-analytics/server/tools/cleanup

go 1.26.0

require (
	github.com/tom-draper/api-analytics/server/database v0.0.0
	github.com/tom-draper/api-analytics/server/tools/config v0.0.0-00010101000000-000000000000
	github.com/tom-draper/api-analytics/server/tools/usage v0.0.0
)

require (
	github.com/fatih/color v1.19.0 // indirect
	github.com/jackc/pgpassfile v1.0.0 // indirect
	github.com/jackc/pgservicefile v0.0.0-20240606120523-5a60cdf6a761 // indirect
	github.com/jackc/pgx/v5 v5.13.0 // indirect
	github.com/jackc/puddle/v2 v2.2.4 // indirect
	github.com/joho/godotenv v1.5.1 // indirect
	github.com/mattn/go-colorable v0.1.16 // indirect
	github.com/mattn/go-isatty v0.0.24 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/sys v0.50.0 // indirect
	golang.org/x/text v0.44.0 // indirect
)

replace (
	github.com/tom-draper/api-analytics/server/database => ../../database
	github.com/tom-draper/api-analytics/server/tools/config => ../config
	github.com/tom-draper/api-analytics/server/tools/usage => ../usage
)
