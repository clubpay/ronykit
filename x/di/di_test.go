package di

import (
	"testing"

	"github.com/clubpay/ronykit/x/datasource"
	"go.uber.org/fx"
)

type testSettings struct {
	DB struct {
		Host string
		Port int
	}
	Redis struct {
		User string
	}
}

func TestGetField(t *testing.T) {
	var s testSettings
	s.DB.Host = "db.local"
	s.DB.Port = 5432
	s.Redis.User = "redis-user"

	if got := getField[string](s, "DB", "Host"); got != "db.local" {
		t.Fatalf("Host = %q, want %q", got, "db.local")
	}
	if got := getField[int](s, "DB", "Port"); got != 5432 {
		t.Fatalf("Port = %d, want %d", got, 5432)
	}
	if got := getField[string](s, "Redis", "User"); got != "redis-user" {
		t.Fatalf("User = %q, want %q", got, "redis-user")
	}
}

func TestGetOptionalField(t *testing.T) {
	var s testSettings
	s.Redis.User = "redis-user"

	// testSettings.Redis has no TLS field: must return the zero value, not panic.
	if got := getOptionalField[bool](s, "Redis", "TLS"); got != false {
		t.Fatalf("TLS = %v, want %v", got, false)
	}

	// Missing parent field must also return the zero value, not panic.
	if got := getOptionalField[string](s, "Cache", "Host"); got != "" {
		t.Fatalf("Cache.Host = %q, want %q", got, "")
	}

	type settingsWithTLS struct {
		Redis struct {
			TLS bool
		}
	}

	var withTLS settingsWithTLS
	withTLS.Redis.TLS = true

	if got := getOptionalField[bool](withTLS, "Redis", "TLS"); got != true {
		t.Fatalf("TLS = %v, want %v", got, true)
	}
}

func TestConfigSearchPath(t *testing.T) {
	// 1. Without CONFIG_DIR env variable
	t.Setenv("CONFIG_DIR", "")
	got := ConfigSearchPath("test_kind")
	want := "./config/test_kind"
	if got != want {
		t.Errorf("ConfigSearchPath() without CONFIG_DIR = %q, want %q", got, want)
	}

	// 2. With CONFIG_DIR env variable
	t.Setenv("CONFIG_DIR", "/custom/config/dir")
	got = ConfigSearchPath("test_kind")
	want = "/custom/config/dir/test_kind"
	if got != want {
		t.Errorf("ConfigSearchPath() with CONFIG_DIR = %q, want %q", got, want)
	}
}

func provideRedis[S any](t *testing.T, set *S) datasource.RedisParams {
	t.Helper()

	var got datasource.RedisParams

	app := fx.New(
		fx.NopLogger,
		fx.Supply(set),
		ProvideRedisParams[S](),
		fx.Populate(&got),
	)
	if err := app.Err(); err != nil {
		t.Fatal(err)
	}

	return got
}

func TestProvideRedisParamsDBNumber(t *testing.T) {
	type withDB struct {
		Redis struct {
			Host     string
			Port     int
			User     string
			Pass     string
			DBNumber int
		}
	}

	var s withDB
	s.Redis.Host = "redis.local"
	s.Redis.Port = 6379
	s.Redis.DBNumber = 48

	if got := provideRedis(t, &s); got.DBNumber != 48 {
		t.Fatalf("DBNumber = %d, want 48", got.DBNumber)
	}
}

// Settings structs that predate the DBNumber field must keep working and stay on DB 0.
func TestProvideRedisParamsWithoutDBNumber(t *testing.T) {
	type withoutDB struct {
		Redis struct {
			Host string
			Port int
			User string
			Pass string
		}
	}

	var s withoutDB
	s.Redis.Host = "redis.local"
	s.Redis.Port = 6379

	if got := provideRedis(t, &s); got.DBNumber != 0 || got.Host != "redis.local" {
		t.Fatalf("got %+v, want DBNumber 0 and Host redis.local", got)
	}
}
