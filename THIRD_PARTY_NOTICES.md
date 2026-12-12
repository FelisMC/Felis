# Third-Party Notices (all)

## Felis

- **License**: AGPL-3.0-only (`LICENSE`)
- **Source**: https://github.com/FelisMC/Felis

This artifact may distribute unmodified upstream binaries alongside Felis. Corresponding Source locations and verbatim license texts are listed below in fulfillment of GPL-3.0 Section 6(d), Apache-2.0 Section 4(a), and MIT notice requirements.

For GPL-3.0-only components, exact upstream source archives at the commits listed below are also bundled in `felis-gpl-sources.tar.gz` attached to each tagged Felis GitHub Release.

## Velocity Proxy Stack

### PaperMC Velocity (3.5.1)

- **License**: GPL-3.0-only (`deploy/licenses/GPL-3.0.txt`)
- **Artifact SHA-256**: `b4e3164df5377346854dc6cb9e6a78022b1946ff69e89676313f5f6f1c6f0fb3`
- **Corresponding Source (commit)**: https://github.com/PaperMC/Velocity/tree/4498f1e03d3ef8b2005bb19a430cc78665ea3923
- **Corresponding Source (archive)**: https://github.com/PaperMC/Velocity/archive/4498f1e03d3ef8b2005bb19a430cc78665ea3923.tar.gz

### ViaVersion (5.12.0)

- **License**: GPL-3.0-only (`deploy/licenses/GPL-3.0.txt`)
- **Artifact SHA-256**: `72c40a6a702d67f226fc9a0d8ad82aba1483fdabe2e6159bcdddb2dc070750b0`
- **Corresponding Source (commit)**: https://github.com/ViaVersion/ViaVersion/tree/50aa9fa3adfd4e40d5133383efadd29ae437906a
- **Corresponding Source (archive)**: https://github.com/ViaVersion/ViaVersion/archive/50aa9fa3adfd4e40d5133383efadd29ae437906a.tar.gz

### ViaBackwards (5.12.0)

- **License**: GPL-3.0-only (`deploy/licenses/GPL-3.0.txt`)
- **Artifact SHA-256**: `194e9250224632274d7b3c17e411e031a9223c1863c6f5138d53c721f07ab78d`
- **Corresponding Source (commit)**: https://github.com/ViaVersion/ViaBackwards/tree/321f708674eb8a2c12fcabc208e9aa6e1e413dc3
- **Corresponding Source (archive)**: https://github.com/ViaVersion/ViaBackwards/archive/321f708674eb8a2c12fcabc208e9aa6e1e413dc3.tar.gz

### ViaRewind (4.2.0)

- **License**: GPL-3.0-only (`deploy/licenses/GPL-3.0.txt`)
- **Artifact SHA-256**: `d6634ba57bb82d5161c68dfb393571cdf40511a0beb1b04b8c7ed794a3532c6a`
- **Corresponding Source (commit)**: https://github.com/ViaVersion/ViaRewind/tree/d8e474605353bc4c29486482acf49ae36ac2ed43
- **Corresponding Source (archive)**: https://github.com/ViaVersion/ViaRewind/archive/d8e474605353bc4c29486482acf49ae36ac2ed43.tar.gz

## Login Space

### LOOHP/Limbo (2026.0.3-ALPHA, Minecraft 26.3)

- **License**: Apache-2.0 (`deploy/licenses/Apache-2.0.txt`)
- **Artifact SHA-256**: `a2de91fcaa2255aed8a111b8786f370213423c7798eee778c00d016d83aa65d2`
- **Source (commit)**: https://github.com/LOOHP/Limbo/tree/d651aee5f413ed8f3f43227f0cb3d68f4c5d8a0b
- **Source (archive)**: https://github.com/LOOHP/Limbo/archive/d651aee5f413ed8f3f43227f0cb3d68f4c5d8a0b.tar.gz

## Paper Server Stack

### PaperMC Paper (Minecraft 26.3)

- **License**: GPL-3.0-only with contributor MIT permissions (`deploy/licenses/GPL-3.0.txt`, `deploy/licenses/Paper-LICENSE.txt`)
- **Artifact SHA-256**: `49399919246cbf443efc8507447dc948eb7477c41be560b0e87e2a455aff824a`
- **Corresponding Source (commit)**: https://github.com/PaperMC/Paper/tree/beac08f83f965f86453bb0ef2803329d1ae8f443
- **Corresponding Source (archive)**: https://github.com/PaperMC/Paper/archive/beac08f83f965f86453bb0ef2803329d1ae8f443.tar.gz

### LuckPerms (5.5.95)

- **License**: MIT (`deploy/licenses/MIT-LuckPerms.txt`)
- **Artifact SHA-256**: `f559bad1effa0eaa00f44191d13512dcce962f271186043ed7ee1c10f39f36cf`
- **Source (commit)**: https://github.com/LuckPerms/LuckPerms/tree/50d43bb6cfff7c1209ef1ea6cc37ed996862c5fb
- **Source (archive)**: https://github.com/LuckPerms/LuckPerms/archive/50d43bb6cfff7c1209ef1ea6cc37ed996862c5fb.tar.gz

## Base Container Images

- **Eclipse Temurin JRE** (`eclipse-temurin:21-jre`, `eclipse-temurin:25-jre`): OpenJDK under GPL-2.0-only with Classpath Exception (source and build scripts at https://adoptium.net/ and https://github.com/adoptium/temurin-build) and Ubuntu base packages (sources via Ubuntu package archives).
- **Google Distroless Static** (`gcr.io/distroless/static-debian12:nonroot`): Debian 12 base files and CA certificates (sources via Debian snapshot/package archives at https://snapshot.debian.org/).
