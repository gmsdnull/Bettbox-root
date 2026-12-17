package com.appshub.bettbox.plugins

import android.content.Context
import android.os.Build
import android.os.Process
import com.appshub.bettbox.BettboxApplication
import java.io.File
import java.io.FileOutputStream
import java.io.IOException
import java.security.MessageDigest
import java.util.Properties
import java.util.UUID
import java.util.zip.ZipFile

/** Installs an APK-owned, independently supervised Root runtime. */
internal object AppRootRuntime {
    private const val HOME = "/data/adb/bettbox"
    private const val META_ASSET = "bettbox-root.properties"
    private const val PAYLOAD_ASSET = "bettbox-root-payload.zip"
    private const val MAX_PAYLOAD_BYTES = 96L * 1024 * 1024
    private const val MAX_MEMBER_BYTES = 80L * 1024 * 1024
    private val SHA256 = Regex("[0-9a-f]{64}")
    private val HEX32 = Regex("[0-9a-f]{32}")

    data class State(
        val payloadAvailable: Boolean,
        val version: String,
        val installed: Boolean,
        val installedVersion: String,
        val serviceStarted: Boolean,
    ) {
        fun toMap(manager: String): Map<String, Any> = mapOf(
            "payloadAvailable" to payloadAvailable,
            "bundledVersion" to version,
            "installed" to installed,
            "installedVersion" to installedVersion,
            "manager" to manager,
            "serviceStarted" to serviceStarted,
        )
    }

    internal data class Payload(
        val version: String,
        val archiveHash: String,
        val releaseId: String,
        val abi: String,
        val binaryHash: String,
        val networkHash: String,
        val data: Map<String, Pair<String, String>>,
    )

    internal data class DeploymentOutcome(val deployed: Boolean, val restored: Boolean)

    internal data class StartupOutcome(val started: Boolean, val restored: Boolean)

    internal data class ActiveRuntimeInfo(
        val installed: Boolean,
        val releaseId: String?,
        val running: Boolean,
        val version: String,
    )

    internal fun deploymentRollbackCommand(
        home: String,
        releaseId: String,
        packageName: String,
        uid: Int,
        path: String = "/system/bin:/system/xbin",
    ): String {
        require(HEX32.matches(releaseId))
        require(packageName.matches(Regex("[A-Za-z0-9_.]+")) && uid >= 10000)
        val old = "$home/app-runtime/releases/$releaseId"
        return listOf(
            "set -u",
            "umask 077",
            "PATH=${quote(path)}; export PATH",
            "[ \"\$(id -u)\" = 0 ] || exit 126",
            "owner_package=''; owner_uid=''",
            "while IFS='=' read -r key value; do case \"\$key\" in package) owner_package=\$value ;; package_uid) owner_uid=\$value ;; esac; done < ${quote("$home/app-runtime/owner")}",
            "[ \"\$owner_package\" = '$packageName' ] && [ \"\$owner_uid\" = '$uid' ] || exit 127",
            "[ -x ${quote("$old/bettboxd")} ] && [ -f ${quote("$old/network.sh")} ] || exit 128",
            "${quote("$old/bettboxd")} app-stop --data-dir ${quote(home)} --network-script ${quote("$old/network.sh")} || exit 130",
            "printf '%s\\n' '$releaseId' > ${quote("$home/app-runtime/active.new")} && chown 0:0 ${quote("$home/app-runtime/active.new")} && chmod 600 ${quote("$home/app-runtime/active.new")} && mv -f ${quote("$home/app-runtime/active.new")} ${quote("$home/app-runtime/active")} || exit 129",
            "exec ${quote("$old/bettboxd")} app-run --data-dir ${quote(home)} --network-script ${quote("$old/network.sh")}",
        ).joinToString("\n")
    }

    internal fun appOwnerCheckCommand(packageName: String, uid: Int): String {
        require(packageName.matches(Regex("[A-Za-z0-9_.]+")) && uid >= 10000)
        return "old_owner_package=''; old_owner_uid=''; if [ -s '$HOME/app-runtime/owner' ]; then while IFS='=' read -r key value; do case \"\$key\" in package) old_owner_package=\$value ;; package_uid) old_owner_uid=\$value ;; esac; done < '$HOME/app-runtime/owner'; [ \"\$old_owner_package\" = '$packageName' ] && [ \"\$old_owner_uid\" = '$uid' ] || { echo 'Different App owner' >&2; exit 127; }; fi"
    }

    internal fun deployWithRollback(
        command: String,
        releaseId: String,
        previousRelease: String?,
        packageName: String,
        uid: Int,
        home: String = HOME,
        runRoot: (String, Long) -> Pair<Int, String>,
    ): DeploymentOutcome {
        val deployed = runCatching { runRoot(command, 60_000) }.getOrNull()
            ?.let { it.first == 0 && it.second.contains("BETTBOX_APP_DEPLOYED:$releaseId") } == true
        if (deployed) return DeploymentOutcome(deployed = true, restored = false)
        val restored = previousRelease?.let { release ->
            runCatching {
                runRoot(deploymentRollbackCommand(home, release, packageName, uid), 60_000)
            }.getOrNull()?.let {
                it.first == 0 && hasMarker(it.second, "BETTBOX_APP_RUNNING:1")
            } == true
        } ?: false
        return DeploymentOutcome(deployed = false, restored = restored)
    }

    internal fun startWithRollback(
        command: String,
        previousRelease: String?,
        packageName: String,
        uid: Int,
        home: String = HOME,
        runRoot: (String, Long) -> Pair<Int, String>,
    ): StartupOutcome {
        val started = runCatching { runRoot(command, 30_000) }.getOrNull()
            ?.let { it.first == 0 && hasMarker(it.second, "BETTBOX_APP_RUNNING:1") } == true
        if (started) return StartupOutcome(started = true, restored = false)

        val restored = previousRelease?.let { release ->
            runCatching {
                runRoot(deploymentRollbackCommand(home, release, packageName, uid), 60_000)
            }.getOrNull()?.let {
                it.first == 0 && hasMarker(it.second, "BETTBOX_APP_RUNNING:1")
            } == true
        } ?: false
        return StartupOutcome(started = false, restored = restored)
    }

    fun inspect(
        context: Context = BettboxApplication.getAppContext(),
        runRoot: (String, Long) -> Pair<Int, String>,
    ): State {
        val payload = runCatching { readPayload(context) }.getOrNull()
        val runtime = readRuntimeInfo(runRoot)
        return State(
            payloadAvailable = payload != null,
            version = payload?.version.orEmpty(),
            installed = runtime.installed,
            installedVersion = runtime.version,
            serviceStarted = runtime.running,
        )
    }

    fun install(
        context: Context = BettboxApplication.getAppContext(),
        runRoot: (String, Long) -> Pair<Int, String>,
    ): Pair<String, String> {
        val previousRelease = readActiveRelease(runRoot)
        val payload = readPayload(context).copy(releaseId = newReleaseId())
        val stageDir = File(context.noBackupFilesDir, "root-manager/app-runtime/${payload.releaseId}")
        if (!stageDir.isDirectory && !stageDir.mkdirs()) fail("payload_storage", "无法创建 Root 运行文件暂存目录。")
        val daemon = File(stageDir, "bettboxd")
        val network = File(stageDir, "network.sh")
        try {
            extractVerified(context, payload, daemon, network)
            val stagedData = linkedMapOf<String, File>()
            payload.data.forEach { (name, _) ->
                val target = File(stageDir, name)
                extractDataVerified(context, payload, name, target)
                stagedData[name] = target
            }
            val deployment = deployWithRollback(
                deployCommand(payload, daemon, network, stagedData, context.packageName, Process.myUid()),
                payload.releaseId,
                previousRelease,
                context.packageName,
                Process.myUid(),
                runRoot = runRoot,
            )
            if (!deployment.deployed) {
                val details = if (deployment.restored) "旧版 App Root 后台已恢复。" else "无法确认旧版 App Root 后台恢复，请检查 Root 日志。"
                throw RootRuntimeException("root_deploy_failed", "App Root 运行文件部署失败。$details")
            }
            val startup = startWithRollback(
                runCommand(payload.releaseId),
                previousRelease,
                context.packageName,
                Process.myUid(),
                runRoot = runRoot,
            )
            if (!startup.started) {
                val details = if (startup.restored) "旧版 App Root 后台已恢复。" else "无法确认旧版 App Root 后台恢复，请检查 Root 日志。"
                throw RootRuntimeException("root_start_failed", "App Root 后台未能启动。$details")
            }
            val token = pairInstalledRuntimeAndPrune(payload.releaseId, runRoot)
            return payload.version to token
        } catch (error: RootRuntimeException) {
            throw error
        } catch (_: Exception) {
            throw RootRuntimeException("root_payload_invalid", "APK 内置的 App Root 运行文件校验或部署失败；原有 App Root 文件与配置未卸载。")
        } finally {
            stageDir.deleteRecursively()
        }
    }

    @Suppress("UNUSED_PARAMETER")
    fun pair(
        context: Context = BettboxApplication.getAppContext(),
        runRoot: (String, Long) -> Pair<Int, String>,
    ): String = pairActiveRuntime(runRoot)

    internal fun pairActiveRuntime(runRoot: (String, Long) -> Pair<Int, String>): String {
        val releaseId = readActiveRelease(runRoot)
            ?: fail("root_runtime_missing", "尚未部署 App Root 后台，请先安装 App Root 服务。")
        val started = runRoot(runCommand(releaseId), 20_000)
        if (started.first != 0 || !hasMarker(started.second, "BETTBOX_APP_RUNNING:1")) {
            fail("root_start_failed", "App Root 后台未能启动。")
        }
        return pairToken(releaseId, runRoot)
    }

    fun uninstall(
        context: Context = BettboxApplication.getAppContext(),
        runRoot: (String, Long) -> Pair<Int, String>,
    ): State {
        val info = inspect(context, runRoot)
        if (!info.installed) return info
        val releaseId = readActiveRelease(runRoot)
            ?: fail("root_runtime_missing", "无法确认当前 App Root 版本，请检查 Root 状态后重试。")
        val result = runRoot(uninstallCommand(releaseId), 25_000)
        if (result.first != 0 || !result.second.contains("BETTBOX_APP_STOPPED:1")) {
            fail("root_stop_failed", "无法确认 App Root 后台和网络接管均已停止；请检查 Root 日志后重试。")
        }
        return inspect(context, runRoot)
    }

    private fun readPayload(context: Context): Payload {
        val properties = Properties()
        try { context.assets.open(META_ASSET).use(properties::load) }
        catch (_: IOException) { fail("payload_missing", "当前 APK 不包含 App Root 运行文件。") }
        val version = properties.getProperty("version")?.takeIf { it.isNotBlank() }
            ?: fail("payload_invalid", "App Root 运行文件版本无效。")
        val archiveHash = properties.getProperty("sha256")?.lowercase()?.takeIf(SHA256::matches)
            ?: fail("payload_invalid", "App Root 运行文件校验信息无效。")
        if (properties.getProperty("protocolVersion") != "1") fail("payload_invalid", "App Root 控制协议版本不兼容。")
        val abi = Build.SUPPORTED_ABIS.firstOrNull { it == "x86_64" || it == "arm64-v8a" }
            ?: fail("abi_unsupported", "此设备的 CPU 架构暂不支持 App Root。")
        ZipFile(stageArchive(context, archiveHash)).use { zip ->
            val sumsEntry = zip.getEntry("files.sha256") ?: fail("payload_invalid", "Root 运行包缺少文件校验清单。")
            val sums = zip.getInputStream(sumsEntry).bufferedReader(Charsets.US_ASCII).use { it.readLines() }
            val expected = LinkedHashMap<String, String>()
            for (line in sums) {
                if (line.length < 67 || !SHA256.matches(line.substring(0, 64)) || line.substring(64, 66) != "  ") {
                    fail("payload_invalid", "Root 运行包文件校验清单格式无效。")
                }
                val path = line.substring(66)
                if (path.startsWith("/") || path.split('/').any { it == ".." || it.isEmpty() } || expected.put(path, line.substring(0, 64)) != null) {
                    fail("payload_invalid", "Root 运行包包含重复或越界路径。")
                }
            }
            val entries = zip.entries()
            while (entries.hasMoreElements()) {
                val entry = entries.nextElement()
                if (entry.isDirectory || entry.name == "files.sha256" || entry.name.startsWith("META-INF/")) continue
                if (entry.name !in expected || entry.size < 0 || entry.size > MAX_MEMBER_BYTES) fail("payload_invalid", "Root 运行包文件清单不一致。")
                val actual = zip.getInputStream(entry).use(::sha256)
                if (actual != expected[entry.name]) fail("payload_invalid", "Root 运行包文件校验失败：${entry.name}")
            }
            val binaryPath = "bin/$abi/bettboxd"
            val networkPath = "scripts/network.sh"
            val binaryHash = expected[binaryPath] ?: fail("abi_unsupported", "Root 运行包缺少当前架构的后台程序。")
            val networkHash = expected[networkPath] ?: fail("payload_invalid", "Root 运行包缺少网络管理脚本。")
            val data = listOf("GeoSite.dat", "geoip.metadb", "ASN.mmdb", "BundleMRS.7z").associateWith { name ->
                val path = "geodata/$name"
                path to (expected[path] ?: fail("payload_invalid", "Root 运行包缺少规则数据：$name"))
            }
            return Payload(version, archiveHash, archiveHash.take(32), abi, binaryHash, networkHash, data)
        }
    }

    private fun stageArchive(context: Context, expected: String): File {
        val directory = File(context.noBackupFilesDir, "root-manager/app-runtime").apply {
            if (!isDirectory && !mkdirs()) fail("payload_storage", "无法准备 App Root 暂存目录。")
        }
        val target = File(directory, "app-${expected.take(16)}.zip")
        if (target.isFile && sha256(target) == expected) return target
        val temporary = File(directory, ".app-${expected.take(16)}.tmp")
        temporary.delete()
        try {
            val digest = MessageDigest.getInstance("SHA-256")
            var total = 0L
            context.assets.open(PAYLOAD_ASSET).use { input -> FileOutputStream(temporary).use { output ->
                val buffer = ByteArray(64 * 1024)
                while (true) {
                    val length = input.read(buffer); if (length < 0) break
                    total += length; if (total > MAX_PAYLOAD_BYTES) fail("payload_invalid", "App Root 运行包超出大小限制。")
                    digest.update(buffer, 0, length); output.write(buffer, 0, length)
                }
                output.fd.sync()
            } }
            if (digest.digest().toHex() != expected) fail("payload_invalid", "App Root 运行包 SHA-256 校验失败。")
            if ((target.exists() && !target.delete()) || !temporary.renameTo(target)) fail("payload_storage", "无法保存 App Root 运行包。")
            return target
        } catch (error: RootRuntimeException) { temporary.delete(); throw error }
        catch (_: Exception) { temporary.delete(); fail("payload_missing", "无法读取 App Root 运行包。") }
    }

    private fun extractVerified(context: Context, payload: Payload, daemon: File, network: File) {
        ZipFile(stageArchive(context, payload.archiveHash)).use { zip ->
            copyEntry(zip, "bin/${payload.abi}/bettboxd", payload.binaryHash, daemon)
            copyEntry(zip, "scripts/network.sh", payload.networkHash, network)
        }
    }

    private fun extractDataVerified(context: Context, payload: Payload, name: String, target: File) {
        ZipFile(stageArchive(context, payload.archiveHash)).use { zip ->
            val (path, hash) = payload.data.getValue(name)
            copyEntry(zip, path, hash, target)
        }
    }

    private fun copyEntry(zip: ZipFile, path: String, expected: String, target: File) {
        if (target.isFile && sha256(target) == expected) return
        val entry = zip.getEntry(path) ?: fail("payload_invalid", "Root 运行包缺少文件：$path")
        val temporary = File(target.parentFile, ".${target.name}.tmp")
        temporary.delete()
        val digest = MessageDigest.getInstance("SHA-256")
        zip.getInputStream(entry).use { input -> FileOutputStream(temporary).use { output ->
            val buffer = ByteArray(64 * 1024)
            while (true) { val n = input.read(buffer); if (n < 0) break; digest.update(buffer, 0, n); output.write(buffer, 0, n) }
            output.fd.sync()
        } }
        if (digest.digest().toHex() != expected || (target.exists() && !target.delete()) || !temporary.renameTo(target)) {
            temporary.delete(); fail("payload_invalid", "Root 运行包文件校验失败：$path")
        }
    }

    internal fun deployCommand(payload: Payload, daemon: File, network: File, data: Map<String, File>, packageName: String, uid: Int): String {
        require(packageName.matches(Regex("[A-Za-z0-9_.]+")) && uid >= 10000)
        val release = "$HOME/app-runtime/releases/${payload.releaseId}"
        val temp = "$HOME/app-runtime/releases/.install-${payload.releaseId}-\$\$"
        val script = mutableListOf(
            "set -u", "umask 077", "PATH=/system/bin:/system/xbin; export PATH",
            "[ \"\$(id -u)\" = 0 ] || exit 126",
            "[ ! -L '$HOME/app-runtime' ] && [ ! -L '$HOME/app-runtime/releases' ] || exit 121",
            appOwnerCheckCommand(packageName, uid),
            "mkdir -p '$HOME/app-runtime/releases' '$HOME/run' '$HOME/logs'",
            "chown 0:0 '$HOME' '$HOME/app-runtime' '$HOME/app-runtime/releases' '$HOME/run' '$HOME/logs'",
            "chmod 700 '$HOME' '$HOME/app-runtime' '$HOME/app-runtime/releases' '$HOME/run' '$HOME/logs'",
            "mkdir '$temp' 2>/dev/null || exit 120",
            "cp ${quote(daemon.absolutePath)} '$temp/bettboxd' && chmod 700 '$temp/bettboxd' || { rm -rf '$temp'; exit 122; }",
            "cp ${quote(network.absolutePath)} '$temp/network.sh' && chmod 700 '$temp/network.sh' || { rm -rf '$temp'; exit 122; }",
            "[ \"\$(sha256sum '$temp/bettboxd' | cut -d' ' -f1)\" = '${payload.binaryHash}' ] && [ \"\$(sha256sum '$temp/network.sh' | cut -d' ' -f1)\" = '${payload.networkHash}' ] || { rm -rf '$temp'; exit 123; }",
            "[ ! -e '$release' ] && [ ! -L '$release' ] || { rm -rf '$temp'; exit 124; }",
            "mv '$temp' '$release' || { rm -rf '$temp'; exit 124; }",
        )
        data.forEach { (name, file) ->
            script += "[ ! -L '$HOME/$name' ] || exit 125; if [ ! -f '$HOME/$name' ]; then cp ${quote(file.absolutePath)} '$HOME/$name.new' && chown 0:0 '$HOME/$name.new' && chmod 600 '$HOME/$name.new' && mv '$HOME/$name.new' '$HOME/$name' || exit 126; fi"
        }
        script += listOf(
            "previous_release=\$(cat '$HOME/app-runtime/active' 2>/dev/null || true)",
            "case \"\$previous_release\" in ''|*[!0-9a-f]*) previous_release='' ;; esac; [ \"\${#previous_release}\" = 32 ] || previous_release=''",
            // Use the newly staged, hash-verified daemon to stop the active
            // runtime. This allows repair when the previous binary is damaged.
            "if [ -n \"\$previous_release\" ]; then '$release/bettboxd' app-stop --data-dir '$HOME' --network-script '$release/network.sh' || exit 129; fi",
            "printf 'package=%s\\npackage_uid=%s\\nprevious_release=%s\\n' '${packageName}' '$uid' \"\$previous_release\" > '$HOME/app-runtime/owner.new' && chown 0:0 '$HOME/app-runtime/owner.new' && chmod 600 '$HOME/app-runtime/owner.new' && mv '$HOME/app-runtime/owner.new' '$HOME/app-runtime/owner' || exit 128",
            "exec 9>'$HOME/run/supervisor.lock' || exit 130; lock=0; i=0; while [ \"\$i\" -lt 30 ]; do if command -v flock >/dev/null 2>&1; then flock -n -x 0 <&9 && lock=1; elif [ -x /data/adb/ksu/bin/busybox ]; then /data/adb/ksu/bin/busybox flock -n -x 0 <&9 && lock=1; elif [ -x /data/adb/magisk/busybox ]; then /data/adb/magisk/busybox flock -n -x 0 <&9 && lock=1; fi; [ \"\$lock\" = 1 ] && break; sleep 1; i=\$((i+1)); done; [ \"\$lock\" = 1 ] || exit 131",
            "printf '%s\\n' '${payload.releaseId}' > '$HOME/app-runtime/active.new' && chown 0:0 '$HOME/app-runtime/active.new' && chmod 600 '$HOME/app-runtime/active.new' && mv '$HOME/app-runtime/active.new' '$HOME/app-runtime/active' || exit 132",
            "printf 'BETTBOX_APP_DEPLOYED:${payload.releaseId}\\n'",
        )
        return script.joinToString("\n")
    }

    private fun runCommand(releaseId: String): String {
        require(HEX32.matches(releaseId))
        return "exec '$HOME/app-runtime/releases/$releaseId/bettboxd' app-run --data-dir '$HOME' --network-script '$HOME/app-runtime/releases/$releaseId/network.sh'"
    }

    private fun pairToken(releaseId: String, runRoot: (String, Long) -> Pair<Int, String>): String {
        require(HEX32.matches(releaseId))
        val command = "exec '$HOME/app-runtime/releases/$releaseId/bettboxd' pair --data-dir '$HOME'"
        return checkedToken(runRoot(command, 20_000))
    }

    internal fun uninstallCommand(releaseId: String): String {
        require(HEX32.matches(releaseId))
        return "exec '$HOME/app-runtime/releases/$releaseId/bettboxd' app-uninstall --data-dir '$HOME' --network-script '$HOME/app-runtime/releases/$releaseId/network.sh'"
    }

    internal fun pruneCommand(releaseId: String): String {
        require(HEX32.matches(releaseId))
        return "exec '$HOME/app-runtime/releases/$releaseId/bettboxd' app-prune --data-dir '$HOME' --network-script '$HOME/app-runtime/releases/$releaseId/network.sh'"
    }

    internal fun pairInstalledRuntimeAndPrune(
        releaseId: String,
        runRoot: (String, Long) -> Pair<Int, String>,
    ): String {
        val token = pairToken(releaseId, runRoot)
        pruneInactiveReleasesBestEffort(releaseId, runRoot)
        return token
    }

    internal fun pruneInactiveReleasesBestEffort(
        releaseId: String,
        runRoot: (String, Long) -> Pair<Int, String>,
    ) {
        try {
            runRoot(pruneCommand(releaseId), 30_000)
        } catch (_: Exception) {
            // Pruning is maintenance after a healthy install; it must not turn a
            // successful start and pairing into a reported deployment failure.
        }
    }

    internal fun infoCommand(): String = listOf(
        "[ ! -L '$HOME/app-runtime' ] && [ ! -L '$HOME/app-runtime/releases' ] || { echo 'Invalid App Root runtime path' >&2; exit 1; }",
        "active='$HOME/app-runtime/active'",
        "if [ ! -e \"\$active\" ] && [ ! -L \"\$active\" ]; then printf 'BETTBOX_APP_INFO:0|none|0|\\n'; exit 0; fi",
        "[ ! -L \"\$active\" ] && [ -f \"\$active\" ] || { echo 'Invalid App Root active file' >&2; exit 1; }",
        "active_size=\$(wc -c < \"\$active\" | tr -d '[:space:]') || exit 1",
        "[ \"\$active_size\" = 33 ] || { echo 'Invalid App Root active file size' >&2; exit 1; }",
        "active_lines=\$(wc -l < \"\$active\" | tr -d '[:space:]') || exit 1",
        "[ \"\$active_lines\" = 1 ] || { echo 'Invalid App Root active file lines' >&2; exit 1; }",
        "r=\$(cat \"\$active\") || exit 1",
        "case \"\$r\" in ???????????????????????????????? ) ;; *) echo 'Invalid App Root active release' >&2; exit 1 ;; esac",
        "case \"\$r\" in *[!0-9a-f]*) echo 'Invalid App Root active release' >&2; exit 1 ;; esac",
        "release_dir='$HOME/app-runtime/releases/'\"\$r\"",
        "[ -x \"\$release_dir/bettboxd\" ] && [ -f \"\$release_dir/network.sh\" ] || { echo 'App Root active release is missing files' >&2; exit 1; }",
        "exec \"\$release_dir/bettboxd\" app-info --data-dir '$HOME' --network-script \"\$release_dir/network.sh\"",
    ).joinToString("\n")

    internal fun readActiveRelease(runRoot: (String, Long) -> Pair<Int, String>): String? =
        parseActiveRelease(runRoot(activeReleaseCommand(), 8_000))

    internal fun activeReleaseCommand(): String = listOf(
        "[ ! -L '$HOME/app-runtime' ] && [ ! -L '$HOME/app-runtime/releases' ] || { echo 'Invalid App Root runtime path' >&2; exit 1; }",
        "active='$HOME/app-runtime/active'",
        "if [ ! -e \"\$active\" ] && [ ! -L \"\$active\" ]; then printf 'BETTBOX_ACTIVE_RELEASE:none\\n'; exit 0; fi",
        "[ ! -L \"\$active\" ] && [ -f \"\$active\" ] || { echo 'Invalid App Root active file' >&2; exit 1; }",
        "active_size=\$(wc -c < \"\$active\" | tr -d '[:space:]') || exit 1",
        "[ \"\$active_size\" = 33 ] || { echo 'Invalid App Root active file size' >&2; exit 1; }",
        "active_lines=\$(wc -l < \"\$active\" | tr -d '[:space:]') || exit 1",
        "[ \"\$active_lines\" = 1 ] || { echo 'Invalid App Root active file lines' >&2; exit 1; }",
        "r=\$(cat \"\$active\") || exit 1",
        "case \"\$r\" in ???????????????????????????????? ) ;; *) echo 'Invalid App Root active release' >&2; exit 1 ;; esac",
        "case \"\$r\" in *[!0-9a-f]*) echo 'Invalid App Root active release' >&2; exit 1 ;; esac",
        "printf 'BETTBOX_ACTIVE_RELEASE:%s\\n' \"\$r\"",
    ).joinToString("\n")

    internal fun parseActiveRelease(result: Pair<Int, String>): String? {
        if (result.first != 0) fail("root_runtime_state", "无法读取当前 App Root 版本，未开始操作。")
        val values = result.second.lineSequence().mapNotNull { line ->
            line.trim().takeIf { it.startsWith("BETTBOX_ACTIVE_RELEASE:") }
                ?.removePrefix("BETTBOX_ACTIVE_RELEASE:")
        }.toList()
        if (values.size != 1) fail("root_runtime_state", "App Root 未返回唯一的当前版本信息。")
        return when (val value = values.single()) {
            "none" -> null
            else -> value.takeIf(HEX32::matches)
                ?: fail("root_runtime_state", "App Root 当前版本标识无效。")
        }
    }

    internal fun newReleaseId(): String = UUID.randomUUID().toString().replace("-", "")

    internal fun readRuntimeInfo(runRoot: (String, Long) -> Pair<Int, String>): ActiveRuntimeInfo = try {
        parseActiveInfo(runRoot(infoCommand(), 8_000))
    } catch (error: Exception) {
        // Keep a broken active release visible so the verified bundled payload
        // can repair it without executing the damaged daemon.
        val releaseId = parseActiveRelease(runRoot(activeReleaseCommand(), 8_000))
            ?: throw error
        ActiveRuntimeInfo(installed = true, releaseId = releaseId, running = false, version = "")
    }

    internal fun parseActiveInfo(result: Pair<Int, String>): ActiveRuntimeInfo {
        if (result.first != 0) fail("root_runtime_state", "无法读取当前 App Root 版本，未开始操作。")
        val payload = result.second.lineSequence()
            .mapNotNull { line -> line.trim().takeIf { it.startsWith("BETTBOX_APP_INFO:") } }
            .singleOrNull()?.removePrefix("BETTBOX_APP_INFO:")
            ?: fail("root_runtime_state", "App Root 未返回唯一的当前版本信息。")
        val fields = payload.split('|')
        if (fields.size != 4) fail("root_runtime_state", "App Root 版本信息格式无效。")
        return when (fields[0]) {
            "0" -> {
                if (fields[1] != "none" || fields[2] != "0" || fields[3].isNotEmpty()) {
                    fail("root_runtime_state", "App Root 未安装状态格式无效。")
                }
                ActiveRuntimeInfo(installed = false, releaseId = null, running = false, version = "")
            }
            "1" -> {
                val releaseId = fields[1].takeIf(HEX32::matches)
                    ?: fail("root_runtime_state", "App Root 当前版本标识无效。")
                val running = when (fields[2]) {
                    "0" -> false
                    "1" -> true
                    else -> fail("root_runtime_state", "App Root 运行状态无效。")
                }
                if (fields[3].isBlank()) fail("root_runtime_state", "App Root 当前版本号为空。")
                ActiveRuntimeInfo(installed = true, releaseId = releaseId, running = running, version = fields[3])
            }
            else -> fail("root_runtime_state", "App Root 安装状态无效。")
        }
    }

    private fun hasMarker(output: String, marker: String): Boolean =
        output.lineSequence().any { it.trim() == marker }


    private fun checkedToken(result: Pair<Int, String>): String {
        if (result.first != 0) fail("pairing_failed", "Bettbox Root 后台配对失败。")
        return result.second.lineSequence()
            .mapNotNull { Regex("BETTBOX_TOKEN:([0-9a-f]{64})").matchEntire(it.trim())?.groupValues?.get(1) }
            .singleOrNull() ?: fail("pairing_failed", "Bettbox Root 后台未返回有效配对密钥。")
    }

    private fun sha256(file: File): String = file.inputStream().use(::sha256)
    private fun sha256(input: java.io.InputStream): String {
        val digest = MessageDigest.getInstance("SHA-256")
        val buffer = ByteArray(64 * 1024)
        while (true) { val n = input.read(buffer); if (n < 0) break; digest.update(buffer, 0, n) }
        return digest.digest().toHex()
    }
    private fun ByteArray.toHex() = joinToString("") { "%02x".format(it) }
    private fun quote(value: String) = "'" + value.replace("'", "'\"'\"'") + "'"
    private fun fail(code: String, message: String): Nothing = throw RootRuntimeException(code, message)

}

internal class RootRuntimeException(val code: String, message: String) : Exception(message)
