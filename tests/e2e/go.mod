module github.com/Work-Fort/Hive/tests/e2e

go 1.27.0

replace github.com/Work-Fort/Hive => ../../

replace github.com/Work-Fort/Hive/client => ../../client

require (
	github.com/Work-Fort/Hive v0.0.0-00010101000000-000000000000
	github.com/Work-Fort/Hive/client v0.0.0-00010101000000-000000000000
	github.com/Work-Fort/Proto v0.218.0
	github.com/jackc/pgx/v5 v5.14.1
	github.com/lestrrat-go/jwx/v4 v4.10.0
	google.golang.org/protobuf v1.36.12
)

require (
	github.com/aws/aws-sdk-go-v2 v1.51.5 // indirect
	github.com/aws/smithy-go v1.33.1 // indirect
	github.com/jackc/pgpassfile v1.0.0 // indirect
	github.com/jackc/pgservicefile v0.0.0-20240606120523-5a60cdf6a761 // indirect
	github.com/jackc/puddle/v2 v2.2.4 // indirect
	github.com/lestrrat-go/dsig v1.5.1 // indirect
	github.com/lestrrat-go/option/v3 v3.0.0-alpha1 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/text v0.45.0 // indirect
)
