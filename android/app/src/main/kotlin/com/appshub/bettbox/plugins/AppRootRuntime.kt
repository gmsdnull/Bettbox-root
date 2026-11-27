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

    private data class Payload(
        val version: String,
        val archiveHash: String,
        val releaseId: String,
        val abi: String,
        val binaryHash: String,
        val networkHash: String,
        val data: Map<String, Pair<String, String>>,
    )

    fun inspect(
        context: Context = BettboxApplication.getAppContext(),
        runRoot: (String, Long) -> Pair<Int, String>,
    ): State {
        val payload = runCatching { readPayload(context) }.getOrNull()
        val infoResult = runCatching { runRoot(infoCommand(), 8_000) }.getOrNull()
        val fields = infoResult?.takeIf { it.first == 0 }?.second?.lineSequence()
            ?.firstOrNull { it.startsWith("BETTBOX_APP_INFO:") }
            ?.removePrefix("BETTBOX_APP_INFO:")?.split('|')
        val appInstalled = fields?.size == 4 && fields[0] == "1" && HEX32.matches(fields[1])
        val appRunning = appInstalled && fields?.getOrNull(2) == "1"
        val appVersion = if (appInstalled) fields?.get(3).orEmpty() else ""
        return State(
            payloadAvailable = payload != null,
            version = payload?.version.orEmpty(),
            installed = appInstalled,
            installedVersion = appVersion,
            serviceStarted = appRunning,
        )
    }

    fun install(
        context: Context = BettboxApplication.getAppContext(),
        runRoot: (String, Long) -> Pair<Int, String>,
    ): Pair<String, String> {
        val payload = readPayload(context)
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
            val deployment = runRoot(deployCommand(payload, daemon, network, stagedData, context.packageName, Process.myUid()), 60_000)
            if (deployment.first != 0 || !deployment.second.contains("BETTBOX_APP_DEPLOYED:${payload.releaseId}")) {
                throw RootRuntimeException("root_deploy_failed", "App Root 运行文件部署失败，原有 App Root 版本已保留。")
            }
            val started = runRoot(runCommand(payload), 30_000)
            if (started.first != 0 || !started.second.contains("BETTBOX_APP_RUNNING:1")) {
                val rollback = runRoot(restoreCommand(payload), 60_000)
                val restored = rollback.first == 0 && rollback.second.contains("BETTBOX_ROOT_RESTORED:1")
                val details = if (restored) "已恢复旧版 App Root 后台。" else "原有 App Root 文件与配置仍保留，请稍后重试。"
                throw RootRuntimeException("root_start_failed", "App Root 后台未能启动。$details")
            }
            val token = pairToken(payload, runRoot)
            return payload.version to token
        } catch (error: RootRuntimeException) {
            throw error
        } catch (_: Exception) {
            throw RootRuntimeException("root_payload_invalid", "APK 内置的 App Root 运行文件校验或部署失败；原有 App Root 文件与配置未卸载。")
        }
    }

    fun pair(
        context: Context = BettboxApplication.getAppContext(),
        runRoot: (String, Long) -> Pair<Int, String>,
    ): String {
        val info = inspect(context, runRoot)
        if (!info.installed) fail("root_runtime_missing", "尚未部署 App Root 后台，请先安装 App Root 服务。")
        val payload = readPayload(context)
        val started = runRoot(runCommand(payload), 20_000)
        if (started.first != 0 || !started.second.contains("BETTBOX_APP_RUNNING:1")) {
            fail("root_start_failed", "App Root 后台未能启动。")
        }
        return pairToken(payload, runRoot)
    }

    fun uninstall(
        context: Context = BettboxApplication.getAppContext(),
        runRoot: (String, Long) -> Pair<Int, String>,
    ): State {
        val info = inspect(context, runRoot)
        if (!info.installed) return info
        val payload = readPayload(context)
        val result = runRoot(uninstallCommand(payload), 25_000)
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
        val entry = zip.getEntry(path) ?: fail("payload_invalid", "Root 运行包缺少文件：$path")
        val temporary = File(target.parentFile, ".${target.name}.tmp")
        val digest = MessageDigest.getInstance("SHA-256")
        zip.getInputStream(entry).use { input -> FileOutputStream(temporary).use { output ->
            val buffer = ByteArray(64 * 1024)
            while (true) { val n = input.read(buffer); if (n < 0) break; digest.update(buffer, 0, n); output.write(buffer, 0, n) }
            output.fd.sync()
        } }
        if (digest.digest().toHex() != expected || !temporary.renameTo(target)) {
            temporary.delete(); fail("payload_invalid", "Root 运行包文件校验失败：$path")
        }
    }

    private fun deployCommand(payload: Payload, daemon: File, network: File, data: Map<String, File>, packageName: String, uid: Int): String {
        require(packageName.matches(Regex("[A-Za-z0-9_.]+")) && uid >= 10000)
        val release = "$HOME/app-runtime/releases/${payload.releaseId}"
        val temp = "$HOME/app-runtime/releases/.install-${payload.releaseId}-\$\$"
        val script = mutableListOf(
            "set -u", "umask 077", "PATH=/system/bin:/system/xbin; export PATH",
            "[ \"\$(id -u)\" = 0 ] || exit 126",
            "[ ! -L '$HOME/app-runtime' ] && [ ! -L '$HOME/app-runtime/releases' ] || exit 121",
            "mkdir -p '$HOME/app-runtime/releases' '$HOME/run' '$HOME/logs'",
            "chown 0:0 '$HOME' '$HOME/app-runtime' '$HOME/app-runtime/releases' '$HOME/run' '$HOME/logs'",
            "chmod 700 '$HOME' '$HOME/app-runtime' '$HOME/app-runtime/releases' '$HOME/run' '$HOME/logs'",
            "mkdir '$temp' 2>/dev/null || exit 120",
            "cp ${quote(daemon.absolutePath)} '$temp/bettboxd' && chmod 700 '$temp/bettboxd' || { rm -rf '$temp'; exit 122; }",
            "cp ${quote(network.absolutePath)} '$temp/network.sh' && chmod 700 '$temp/network.sh' || { rm -rf '$temp'; exit 122; }",
            "[ \"\$(sha256sum '$temp/bettboxd' | cut -d' ' -f1)\" = '${payload.binaryHash}' ] && [ \"\$(sha256sum '$temp/network.sh' | cut -d' ' -f1)\" = '${payload.networkHash}' ] || { rm -rf '$temp'; exit 123; }",
            "if [ -e '$release' ]; then [ -f '$release/bettboxd' ] && [ -f '$release/network.sh' ] && rm -rf '$temp' || exit 124; else mv '$temp' '$release' || { rm -rf '$temp'; exit 124; }; fi",
        )
        data.forEach { (name, file) ->
            script += "[ ! -L '$HOME/$name' ] || exit 125; if [ ! -f '$HOME/$name' ]; then cp ${quote(file.absolutePath)} '$HOME/$name.new' && chown 0:0 '$HOME/$name.new' && chmod 600 '$HOME/$name.new' && mv '$HOME/$name.new' '$HOME/$name' || exit 126; fi"
        }
        script += listOf(
            "old_owner=''; [ ! -f '$HOME/app-runtime/owner' ] || old_owner=\$(cat '$HOME/app-runtime/owner')",
            "if [ -n \"\$old_owner\" ]; then case \"\$old_owner\" in *'package_uid=$uid'*) ;; *) echo 'Different App owner' >&2; exit 127 ;; esac; fi",
            "previous_release=\$(cat '$HOME/app-runtime/active' 2>/dev/null || true)",
            "case \"\$previous_release\" in ''|*[!0-9a-f]*) previous_release='' ;; esac; [ \"\${#previous_release}\" = 32 ] || previous_release=''",
            "if [ -n \"\$previous_release\" ]; then old='$HOME/app-runtime/releases/'\$previous_release; \"\$old/bettboxd\" app-stop --data-dir '$HOME' --network-script \"\$old/network.sh\" || exit 129; fi",
            "printf 'package=%s\\npackage_uid=%s\\nprevious_release=%s\\n' '${packageName}' '$uid' \"\$previous_release\" > '$HOME/app-runtime/owner.new' && chown 0:0 '$HOME/app-runtime/owner.new' && chmod 600 '$HOME/app-runtime/owner.new' && mv '$HOME/app-runtime/owner.new' '$HOME/app-runtime/owner' || exit 128",
            "exec 9>'$HOME/run/supervisor.lock' || exit 130; lock=0; i=0; while [ \"\$i\" -lt 30 ]; do if command -v flock >/dev/null 2>&1; then flock -n -x 0 <&9 && lock=1; elif [ -x /data/adb/ksu/bin/busybox ]; then /data/adb/ksu/bin/busybox flock -n -x 0 <&9 && lock=1; elif [ -x /data/adb/magisk/busybox ]; then /data/adb/magisk/busybox flock -n -x 0 <&9 && lock=1; fi; [ \"\$lock\" = 1 ] && break; sleep 1; i=\$((i+1)); done; [ \"\$lock\" = 1 ] || exit 131",
            "printf '%s\\n' '${payload.releaseId}' > '$HOME/app-runtime/active.new' && chown 0:0 '$HOME/app-runtime/active.new' && chmod 600 '$HOME/app-runtime/active.new' && mv '$HOME/app-runtime/active.new' '$HOME/app-runtime/active' || exit 132",
            "printf 'BETTBOX_APP_DEPLOYED:${payload.releaseId}\\n'",
        )
        return script.joinToString("\n")
    }

    private fun runCommand(payload: Payload): String =
        "exec '$HOME/app-runtime/releases/${payload.releaseId}/bettboxd' app-run --data-dir '$HOME' --network-script '$HOME/app-runtime/releases/${payload.releaseId}/network.sh'"

    private fun pairToken(payload: Payload, runRoot: (String, Long) -> Pair<Int, String>): String {
        val command = "exec '$HOME/app-runtime/releases/${payload.releaseId}/bettboxd' pair --data-dir '$HOME'"
        return checkedToken(runRoot(command, 20_000))
    }

    private fun restoreCommand(payload: Payload): String =
        "exec '$HOME/app-runtime/releases/${payload.releaseId}/bettboxd' app-restore --data-dir '$HOME' --network-script '$HOME/app-runtime/releases/${payload.releaseId}/network.sh'"

    private fun uninstallCommand(payload: Payload): String =
        "exec '$HOME/app-runtime/releases/${payload.releaseId}/bettboxd' app-uninstall --data-dir '$HOME' --network-script '$HOME/app-runtime/releases/${payload.releaseId}/network.sh'"

    private fun infoCommand(): String =
        "if [ -f '$HOME/app-runtime/active' ]; then r=\$(cat '$HOME/app-runtime/active'); case \"\$r\" in ???????????????????????????????? ) case \"\$r\" in *[!0-9a-f]*) printf 'BETTBOX_APP_INFO:0|none|0|\\n'; exit 0 ;; esac ;; *) printf 'BETTBOX_APP_INFO:0|none|0|\\n'; exit 0 ;; esac; [ -x '$HOME/app-runtime/releases/'\$r'/bettboxd' ] || exit 1; exec '$HOME/app-runtime/releases/'\$r'/bettboxd' app-info --data-dir '$HOME' --network-script '$HOME/app-runtime/releases/'\$r'/network.sh'; fi; printf 'BETTBOX_APP_INFO:0|none|0|\\n'"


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
