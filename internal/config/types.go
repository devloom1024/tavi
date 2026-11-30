package config

type GlobalConfig struct {
	Defaults DefaultsConfig
	JDKs     map[string]string
	Mavens   map[string]string
}

type DefaultsConfig struct {
	JDK       string `toml:"jdk"`
	Maven     string `toml:"maven"`
	MavenHome string `toml:"maven_home"`
	Settings  string `toml:"settings"`
	LocalRepo string `toml:"local_repo"`
}

type ProjectConfig struct {
	JDK       string `toml:"jdk"`
	Maven     string `toml:"maven"`
	Settings  string `toml:"settings"`
	LocalRepo string `toml:"local_repo"`
}
