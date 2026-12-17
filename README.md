# POS products and open sales

Create products and look them up by barcode. After starting the server below,
run these PowerShell commands with a fresh barcode. Expect 201, 200, 409 and 400.

```powershell
$url='http://127.0.0.1:8080/api/products'
$item='{"barcode":"00177","name":"Milk","price":550}'
$item | curl.exe -i -sS --json '@-' $url
curl.exe -i -sS "$url/barcode/00177"
$item | curl.exe -i -sS --json '@-' $url
'{"barcode":"002","name":"Milk","price":-1}' | curl.exe -i -sS --json '@-' $url
```

POST /api/products returns the saved product including its generated ID.
Supply nonblank barcode and name strings plus a nonnegative integer price in AMD.
Zero is valid. Malformed JSON and invalid fields return 400 with `invalid_product`.

The store uses parameterized INSERT ... RETURNING. PostgreSQL enforces uniqueness
even for concurrent inserts. SQLSTATE 23505 on products_barcode_key maps to
ErrBarcodeExists and HTTP 409 with `barcode_already_exists`. Keep that mapping
in sync if the constraint is renamed. Other database failures return a generic 500.

## Requirements and dependencies

- Go 1.26 or later.
- Docker with Docker Compose for the documented database workflow.
- PostgreSQL 17 (provided by Compose).
- `pgx/v5`: PostgreSQL driver and connection pool. Queries are handwritten SQL.
- `golang-migrate` v4.20.1: a separate Compose tool using numbered up/down SQL
  files. It records applied versions; the API does not automatically change schema.

The Go module name `example.com/pos` is a placeholder until this has a repository URL.

## Run locally (PowerShell)

Open a terminal in this README's directory. Credentials below are for local development.

```powershell
docker compose up -d --wait db
docker compose run --rm migrate
docker compose exec -T db psql -U pos -d pos -v ON_ERROR_STOP=1 -f /seeds/products.sql
go mod download
$env:DATABASE_URL = 'postgres://pos:pos@localhost:5432/pos?sslmode=disable'
go run ./cmd/api
```

The API listens at `127.0.0.1:8080`; `HTTP_ADDR` overrides this. Ctrl+C stops
the server and lets in-flight requests finish. The server checks connectivity
at startup; apply migrations first. An existing local PostgreSQL server can be
used by setting `DATABASE_URL` and applying these same migrations with the migrate CLI.

In another terminal:

```powershell
curl.exe -i http://127.0.0.1:8080/api/products/barcode/4820001234567
curl.exe -i http://127.0.0.1:8080/api/products/barcode/unknown
```

On macOS/Linux use `curl` and `export DATABASE_URL='...'` instead.

Success is HTTP 200 (the generated ID may differ):

```json
{"id":1,"barcode":"4820001234567","name":"Coca-Cola 0.5L","price":500}
```

Unknown barcode: HTTP 404, `{"error":"product_not_found"}`.
Database failure: HTTP 500, `{"error":"internal_server_error"}`; details stay
in server logs. The standard router handles unknown routes and unsupported methods.
Repeated seeding leaves the existing product unchanged.

```powershell
docker compose stop
```

Stopping preserves the named database volume. The down migration drops the
products table and its data; do not roll it back to simply stop development.

## Scan a sale in PowerShell

With the API running, use the Milk product created above and a fresh Bread barcode.
POST /api/sales takes an empty body or {} and returns 201 with OPEN status,
an empty items array and zero total. Each POST /api/sales/{saleID}/items accepts
only a barcode and returns the whole updated sale with status 200.

```powershell
$api = 'http://127.0.0.1:8080/api'
Invoke-RestMethod "$api/products" -Method Post -ContentType application/json -Body '{"barcode":"00277","name":"Bread","price":300}'
$sale = Invoke-RestMethod "$api/sales" -Method Post
$sale | ConvertTo-Json
$items = "$api/sales/$($sale.id)/items"
foreach ($barcode in '00177','00177','00277') {
    $body = @{barcode=$barcode} | ConvertTo-Json
    $sale = Invoke-RestMethod $items -Method Post -ContentType application/json -Body $body
    $sale | ConvertTo-Json -Depth 4
}
$sale.total # 1400 AMD
```

For these prices the totals progress from 550 to 1100 to 1400. Items appear
in first-scan order. Each includes id, product_id, name, price, quantity and subtotal.
Malformed bodies and invalid IDs return 400, missing products or sales return 404,
and closed sales or arithmetic limits return 409. Each successful request counts
as a scan. Retrying after a lost response can increment twice.

## Small architecture

- `cmd/api/main.go`: configuration, connection pool, startup and shutdown.
- `internal/httpapi`: routes and HTTP/JSON translation.
- `internal/product`: Product and the PostgreSQL lookup and creation.
- `internal/sale` handles opening, locking, scanning and calculating totals.
- `migrations`: schema; `seeds`: optional sample data.

The HTTP package defines ProductStore with ByBarcode and Create. Tests supply a fake for both methods. The real SQL is tested separately against PostgreSQL.

`context.Context` carries cancellation and deadlines, not business data. Each
lookup inherits the request context and adds a three-second deadline. Disconnects
or deadlines can cancel database work. `defer cancel()` releases timeout resources.
`pgxpool` reuses connections safely across concurrent HTTP requests.

`QueryRow` sends SQL with a `$1` parameter, so barcode text never becomes SQL code.
`Scan` copies returned columns into Go fields. No rows becomes `ErrNotFound`;
other errors are wrapped with `%w`, which preserves their identity. `errors.Is`
recognizes the expected missing-product case. Unexpected errors become a generic
500 response instead of exposing database internals to clients.

Both stores share the pool. The HTTP package depends on a small interface for
each store. Each transaction uses pgx.BeginFunc with the request deadline.
The callback uses the same transaction for every query. Returning an error
rolls back the work. The caller waits for commit before reporting success.

## Product data decisions

| Column | Type | Rule |
| --- | --- | --- |
| id | BIGINT identity | Primary key, generated by PostgreSQL |
| barcode | TEXT | Unique, nonblank; preserves leading zeros |
| name | TEXT | Nonblank |
| price | BIGINT | Nonnegative, whole AMD |
| created_at | TIMESTAMPTZ | Database timestamp, default now() |
| updated_at | TIMESTAMPTZ | Initially matches created_at, internal only |

Go uses `int64` for price. Here `500` means 500 AMD, explicitly **not** 500
fractional units. No floating point or rounding is involved. A future currency or
fractional-pricing change must introduce an explicit unit contract and migration.
The unique constraint also supplies an index for barcode lookups. No extra index
is needed. `created_at` is stored but omitted from this small API response.

## Migration order and audit scope

Stop old writers before migrating, then restart the updated API. Migration 2
copies created_at into updated_at for existing rows. Both defaults use the same
transaction start time on INSERT. Defaults do nothing on ordinary UPDATE.
Future edits must set updated_at = now(), preserve created_at and append an
UPDATE snapshot in the same transaction.

Migration 3 creates product_history. Each identity id identifies one full snapshot.
The indexed product_id references products.id and restricts deletion. The pair
(product_id, id) supports ordered reads even if the barcode changes. Each row
copies barcode, name, price, created_at and updated_at. Nonblank text and
nonnegative BIGINT prices mirror product constraints. changed_at uses the clock
when the snapshot is written. The operation check permits BASELINE, CREATE and UPDATE.
The migration runner records the version, so normal repeated runs skip the
one-time BASELINE insert. Earlier changes are unknown.

Creating a product now requires two writes. INSERT RETURNING supplies the actual
ID and timestamps for CREATE. A failed snapshot rolls back the product too.
The seed uses a single SQL statement whose WITH clause returns only newly
inserted rows. Repeating the seed produces no extra history. The application
only appends. There are no triggers, so direct SQL can bypass recording and
privileged users can alter history. There is no history API or product editing.

## Sales and concurrency

Migration 4 creates sales with identity id, created_at and status constrained
to OPEN (default) or COMPLETED (reserved). Each sale_items identity identifies
one line. Required sale_id and product_id foreign keys ensure the parent sale
and source product exist. UNIQUE (sale_id, product_id) keeps one line per
product per sale. The first scan copies a nonblank product_name_at_sale and
nonnegative BIGINT price_at_sale. Later scans only increment positive INTEGER
quantity, even if the catalog changes. History is independent of receipt pricing.

SELECT FOR UPDATE on the sale serializes status checks, writes and response
reads until commit. Without coordination two writers could read stale quantities
or race a status change. Future checkout must acquire this same lock first.
ON CONFLICT increments the stored quantity and stops at 2147483647.
Go reads the lines ordered by id inside the transaction. It checks price against
MaxInt64 / quantity before multiplying and subtotal against MaxInt64 minus the
running sum before adding. Any overflow aborts the scan. Totals are derived
from the lines each time, so there is no second persisted total to synchronize.
There is no checkout, manual quantity change, removal or authentication.

Down migrations drop the corresponding tables or column and lose their data.
Only test rollback on a disposable database.

## Tests

```powershell
go test -v ./...
go vet ./...
$env:TEST_DATABASE_URL = 'postgres://pos:pos@localhost:5432/pos?sslmode=disable'
go test -count=1 -v ./...
```

The sales test uses the real HTTP router and PostgreSQL in a separate schema with multiple pool connections. It exercises concurrent scans, snapshots, arithmetic rollback and all up/down scripts. Without `TEST_DATABASE_URL`, the PostgreSQL integration test explicitly skips.
HTTP tests cover success, leading-zero barcodes, unknown products, hidden database
errors, and unsupported methods. The integration test applies the actual SQL in a
uniquely named PostgreSQL schema, inserts and reads a product, checks unknown barcodes,
SQL parameterization, uniqueness and nonnegative prices, then applies the down SQL.
It drops its test schema afterward and leaves existing products alone. The test
database user needs permission to create schemas. It tests SQL files, not the migrate CLI itself;
the run commands above are the end-to-end smoke test.
