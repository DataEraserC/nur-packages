{ callPackage, ... }:
(callPackage ../qoder-app-common.nix { }) {
  pname = "qoder-cn";
  version = "0.6.6";
  url = "https://qoder-app.oss-cn-beijing.aliyuncs.com/qoder-app/releases/latest/Qoder-CN-linux-amd64.deb";
  hash = "sha256-wN51W2q4IL4/jixdeD0B29TzmUjC/Kzjdcw76CMEt9Y=";
  appDir = "Qoder-CN";
  executable = "qoder-cn";
  desktopName = "qoder-cn.desktop";
  mainProgram = "qoder-cn";
  description = "Qoder CN App, Alibaba's agent workbench for human and AI software teams (China edition)";
  homepage = "https://qoder.com.cn/";
  updateScript = ./update.sh;
}
