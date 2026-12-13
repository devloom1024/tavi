package config

type GlobalConfig struct {
	Defaults DefaultsConfig
	JDKs     map[string]string `toml:"-"`
	Mavens   map[string]string `toml:"-"`
}

type DefaultsConfig struct {
	JDK       string `toml:"-"`
	Maven     string `toml:"-"`
	Settings  string `toml:"settings"`
	LocalRepo string `toml:"local_repo"`
}

type ProjectConfig struct {
	JDK       string `toml:"-"`
	Maven     string `toml:"-"`
	Settings  string `toml:"settings"`
	LocalRepo string `toml:"local_repo"`
}
