package maven

import "tavi/internal/toolchain"

type Config struct {
	JDKHome    string
	JavaCmd    string
	MavenHome  string
	Settings   string
	LocalRepo  string
	ProjectDir string

	JavaCmdSource   string
	MavenHomeSource string
	SettingsSource  string
	LocalRepoSource string
	JavaSelection   toolchain.Java
	MavenSelection  toolchain.Maven
}
