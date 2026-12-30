package config

import "time"

// PostgresConfig holds PostgreSQL connection parameters.
type PostgresConfig struct {
	Host     string `yaml:"host" json:"host"`
	Port     int    `yaml:"port" json:"port"`
	User     string `yaml:"user" json:"user"`
	Password string `yaml:"password" json:"password"`
	DBName   string `yaml:"dbname" json:"dbname"`
	SSLMode  string `yaml:"sslmode" json:"sslmode"`
	MaxConns int    `yaml:"max_conns" json:"max_conns"`
}

// ScyllaConfig holds ScyllaDB connection parameters.
type ScyllaConfig struct {
	Hosts                  []string      `yaml:"hosts" json:"hosts"`
	Keyspace               string        `yaml:"keyspace" json:"keyspace"`
	Port                   int           `yaml:"port" json:"port"`
	ConnectTimeout         time.Duration `yaml:"connect_timeout" json:"connect_timeout"`
	Timeout                time.Duration `yaml:"timeout" json:"timeout"`
	WriteTimeout           time.Duration `yaml:"write_timeout" json:"write_timeout"`
	NumConns               int           `yaml:"num_conns" json:"num_conns"`
	ReconnectInterval      time.Duration `yaml:"reconnect_interval" json:"reconnect_interval"`
	ReconnectionMaxRetries int           `yaml:"reconnection_max_retries" json:"reconnection_max_retries"`
	ReconnectionInterval   time.Duration `yaml:"reconnection_interval" json:"reconnection_interval"`
	RetryNumRetries        int           `yaml:"retry_num_retries" json:"retry_num_retries"`
	TCPKeepAlive           time.Duration `yaml:"tcp_keep_alive" json:"tcp_keep_alive"`
	DisableNodeEvents      *bool         `yaml:"disable_node_events" json:"disable_node_events"`
	DisableTopologyEvents  *bool         `yaml:"disable_topology_events" json:"disable_topology_events"`
}

func (c *ScyllaConfig) setDefaults() {
	if c.Port <= 0 {
		c.Port = 9042
	}
	if c.ConnectTimeout <= 0 {
		c.ConnectTimeout = 5 * time.Second
	}
	if c.Timeout <= 0 {
		c.Timeout = 10 * time.Second
	}
	if c.WriteTimeout <= 0 {
		c.WriteTimeout = c.Timeout
	}
	if c.NumConns <= 0 {
		c.NumConns = 4
	}
	if c.ReconnectInterval <= 0 {
		c.ReconnectInterval = 30 * time.Second
	}
	if c.ReconnectionMaxRetries <= 0 {
		c.ReconnectionMaxRetries = 3
	}
	if c.ReconnectionInterval <= 0 {
		c.ReconnectionInterval = 5 * time.Second
	}
	if c.RetryNumRetries <= 0 {
		c.RetryNumRetries = 2
	}
	if c.TCPKeepAlive <= 0 {
		c.TCPKeepAlive = 30 * time.Second
	}
	if c.DisableNodeEvents == nil {
		c.DisableNodeEvents = boolPtr(true)
	}
	if c.DisableTopologyEvents == nil {
		c.DisableTopologyEvents = boolPtr(true)
	}
}

func boolPtr(v bool) *bool {
	return &v
}

// DisableNodeEventsEnabled reports whether gocql node status events are disabled.
func (c ScyllaConfig) DisableNodeEventsEnabled() bool {
	return c.DisableNodeEvents == nil || *c.DisableNodeEvents
}

// DisableTopologyEventsEnabled reports whether gocql topology events are disabled.
func (c ScyllaConfig) DisableTopologyEventsEnabled() bool {
	return c.DisableTopologyEvents == nil || *c.DisableTopologyEvents
}

// RedisConfig holds Redis connection parameters.
type RedisConfig struct {
	Addrs    []string `yaml:"addrs" json:"addrs"`
	Username string   `yaml:"username" json:"username"`
	Password string   `yaml:"password" json:"password"`
	DB       int      `yaml:"db" json:"db"`
	UseTLS   bool     `yaml:"use_tls" json:"use_tls"`
}

// NATSConfig holds NATS connection parameters.
type NATSConfig struct {
	URL                string `yaml:"url" json:"url"`
	DenyStreamRecreate bool   `yaml:"deny_stream_recreate" json:"deny_stream_recreate"`
}

// MinIOConfig holds MinIO / S3-compatible object storage parameters.
type MinIOConfig struct {
	ManagedAvatars bool   `yaml:"managed_avatars" json:"managed_avatars"`
	Endpoint       string `yaml:"endpoint" json:"endpoint"`
	AccessKey      string `yaml:"access_key" json:"access_key"`
	SecretKey      string `yaml:"secret_key" json:"secret_key"`
	Bucket         string `yaml:"bucket" json:"bucket"`
	Region         string `yaml:"region" json:"region"`
	UseSSL         bool   `yaml:"use_ssl" json:"use_ssl"`
	EnsureBucket   *bool  `yaml:"ensure_bucket" json:"ensure_bucket"`
}

// EnsureBucketEnabled reports whether startup should create the bucket when absent.
func (c MinIOConfig) EnsureBucketEnabled() bool {
	return c.EnsureBucket == nil || *c.EnsureBucket
}
