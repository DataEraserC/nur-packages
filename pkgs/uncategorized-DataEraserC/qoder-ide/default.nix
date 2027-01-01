{ callPackage, ... }:
(callPackage ../qoder-common.nix { }) {
  pname = "qoder-ide";
  version = "1.47.1-1798707196";
  url = "https://download.qoder.com/release/latest/qoder-ide_amd64.deb";
  hash = "sha256-dZhJVpARuTueZT+ksM0b7tFlXbRHmgtw00GTh7G6fHk=";
  appDir = "qoder-ide";
  executable = "qoder-ide";
  desktopName = "qoder-ide.desktop";
  iconName = "qoder-ide";
  mainProgram = "qoder-ide";
  description = "Qoder IDE, Alibaba's agentic coding platform (international edition)";
  homepage = "https://qoder.com/";
  updateScript = ./update.sh;
}
