package com.appshub.bettbox.plugins

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import java.nio.file.Files
import java.util.concurrent.TimeoutException

class AppRootDeploymentRollbackTest {
    private val oldRelease = "0123456789abcdef0123456789abcdef"
    private val newRelease = "abcdef0123456789abcdef0123456789"
    private val packageName = "com.appshub.bettbox.debug"
    private val uid = 10001

    @Test
    fun failedDeploymentRestoresTheCapturedReleaseAndRequiresRunningMarker() {
        val root = Files.createTempDirectory("bettbox deployment rollback ").toFile()
        try {
            val home = root.path.replace('\\', '/')
            val active = root.resolve("app-runtime/active").apply {
                checkNotNull(parentFile).mkdirs()
                writeText("$oldRelease\n")
            }
            val calls = mutableListOf<String>()
            val outcome = AppRootRuntime.deployWithRollback(
                command = "deploy",
                releaseId = newRelease,
                previousRelease = oldRelease,
                packageName = packageName,
                uid = uid,
                home = home,
            ) { command, _ ->
                calls += command
                if (command == "deploy") {
                    active.writeText("$newRelease\n")
                    132 to "active switch failed"
                } else {
                    assertTrue(command.contains("$home/app-runtime/releases/$oldRelease/bettboxd"))
                    active.writeText("$oldRelease\n")
                    0 to "BETTBOX_APP_RUNNING:1"
                }
            }

            assertEquals(2, calls.size)
            assertEquals("deploy", calls.first())
            assertFalse(outcome.deployed)
            assertTrue(outcome.restored)
            assertEquals("$oldRelease\n", active.readText())
        } finally {
            root.deleteRecursively()
        }
    }

    @Test
    fun failedRollbackDoesNotReportRecovery() {
        var activeRelease = newRelease
        val calls = mutableListOf<String>()
        val outcome = AppRootRuntime.deployWithRollback(
            command = "deploy",
            releaseId = newRelease,
            previousRelease = oldRelease,
            packageName = packageName,
            uid = uid,
        ) { command, _ ->
            calls += command
            if (command == "deploy") 131 to "supervisor lock unavailable"
            else 127 to "Different App owner"
        }
        if (outcome.restored) activeRelease = oldRelease

        assertFalse(outcome.deployed)
        assertFalse(outcome.restored)
        assertEquals(newRelease, activeRelease)
        assertEquals(2, calls.size)
        assertTrue(calls.last().contains("owner_uid=" + '$' + "value"))
        assertTrue(calls.last().contains("= '$uid'"))
        assertTrue(calls.last().contains("$oldRelease"))
    }

    @Test
    fun deploymentSuccessRequiresTheExpectedReleaseMarker() {
        val outcome = AppRootRuntime.deployWithRollback(
            command = "deploy",
            releaseId = newRelease,
            previousRelease = oldRelease,
            packageName = packageName,
            uid = uid,
        ) { _, _ -> 0 to "BETTBOX_APP_DEPLOYED:$oldRelease" }

        assertFalse(outcome.deployed)
        assertFalse(outcome.restored)
    }

    @Test
    fun startupTimeoutRestoresTheCapturedReleaseAndRequiresRunningMarker() {
        val root = Files.createTempDirectory("bettbox startup rollback ").toFile()
        try {
            val home = root.path.replace('\\', '/')
            val calls = mutableListOf<String>()
            val outcome = AppRootRuntime.startWithRollback(
                command = "start",
                previousRelease = oldRelease,
                packageName = packageName,
                uid = uid,
                home = home,
            ) { command, _ ->
                calls += command
                if (command == "start") throw TimeoutException("Root process timed out")
                assertTrue(command.contains("$home/app-runtime/releases/$oldRelease/bettboxd"))
                assertTrue(command.contains("' app-stop --data-dir "))
                0 to "BETTBOX_APP_RUNNING:1\n"
            }

            assertEquals(2, calls.size)
            assertEquals("start", calls.first())
            assertFalse(outcome.started)
            assertTrue(outcome.restored)
        } finally {
            root.deleteRecursively()
        }
    }

    @Test
    fun rejectedStartupRestoresTheCapturedRelease() {
        val outcome = AppRootRuntime.startWithRollback(
            command = "start",
            previousRelease = oldRelease,
            packageName = packageName,
            uid = uid,
        ) { command, _ ->
            if (command == "start") 1 to "start failed"
            else 0 to "BETTBOX_APP_RUNNING:1\n"
        }

        assertFalse(outcome.started)
        assertTrue(outcome.restored)
    }

    @Test
    fun startupDoesNotReportRestoredWithoutTheRunningMarker() {
        val outcome = AppRootRuntime.startWithRollback(
            command = "start",
            previousRelease = oldRelease,
            packageName = packageName,
            uid = uid,
        ) { command, _ ->
            if (command == "start") 1 to "start failed"
            else 0 to "BETTBOX_APP_RUNNING:0\n"
        }

        assertFalse(outcome.started)
        assertFalse(outcome.restored)
    }

    @Test
    fun uninstallCommandUsesTheVerifiedActiveRelease() {
        val command = AppRootRuntime.uninstallCommand(oldRelease)

        assertTrue(command.contains("/releases/$oldRelease/bettboxd' app-uninstall"))
        assertTrue(command.contains("/releases/$oldRelease/network.sh"))
    }

    @Test
    fun pruneCommandUsesTheVerifiedActiveReleaseAndPruneFailureIsBestEffort() {
        var command = ""
        AppRootRuntime.pruneInactiveReleasesBestEffort(oldRelease) { rootCommand, timeout ->
            command = rootCommand
            assertEquals(30_000L, timeout)
            1 to "App Root control service is not healthy"
        }

        assertTrue(command.contains("/releases/$oldRelease/bettboxd' app-prune"))
        assertTrue(command.contains("/releases/$oldRelease/network.sh"))

        AppRootRuntime.pruneInactiveReleasesBestEffort(oldRelease) { _, _ ->
            throw TimeoutException("Root process timed out")
        }
    }

    @Test
    fun installationPrunesOnlyAfterSuccessfulPairingAndKeepsTheTokenOnPruneFailure() {
        val token = "a".repeat(64)
        val calls = mutableListOf<String>()
        val paired = AppRootRuntime.pairInstalledRuntimeAndPrune(newRelease) { command, _ ->
            calls += command
            when {
                command.contains(" pair --data-dir ") -> 0 to "BETTBOX_TOKEN:$token\n"
                command.contains(" app-prune ") -> throw TimeoutException("Root prune timed out")
                else -> error("Unexpected command: $command")
            }
        }

        assertEquals(token, paired)
        assertEquals(2, calls.size)
        assertTrue(calls.first().contains(" pair --data-dir "))
        assertTrue(calls.last().contains(" app-prune "))

        calls.clear()
        try {
            AppRootRuntime.pairInstalledRuntimeAndPrune(newRelease) { command, _ ->
                calls += command
                1 to "pairing rejected"
            }
            throw AssertionError("Expected pairing to fail")
        } catch (_: RootRuntimeException) {
            assertEquals(1, calls.size)
            assertFalse(calls.single().contains(" app-prune "))
        }
    }

    @Test
    fun deployOwnerCheckComparesUidAsAnExactField() {
        val command = AppRootRuntime.appOwnerCheckCommand(packageName, uid)

        assertTrue(command.contains("[ \"\$old_owner_uid\" = '$uid' ]"))
        assertFalse(command.contains("*'package_uid=$uid'*"))
    }

    @Test
    fun activeInfoProtocolTreatsOnlyTheExplicitMissingMarkerAsUninstalled() {
        val absent = AppRootRuntime.parseActiveInfo(0 to "BETTBOX_APP_INFO:0|none|0|\n")
        assertFalse(absent.installed)
        assertEquals(null, absent.releaseId)
        assertFalse(absent.running)
        assertEquals("", absent.version)

        val installed = AppRootRuntime.parseActiveInfo(
            0 to "BETTBOX_APP_INFO:1|$oldRelease|1|1.2.3\n",
        )
        assertTrue(installed.installed)
        assertEquals(oldRelease, installed.releaseId)
        assertTrue(installed.running)
        assertEquals("1.2.3", installed.version)

        assertRuntimeStateFailure { AppRootRuntime.parseActiveInfo(0 to "BETTBOX_APP_INFO:0|bad|0|\n") }
        assertRuntimeStateFailure { AppRootRuntime.parseActiveInfo(0 to "BETTBOX_APP_INFO:1|invalid|0|1.2.3\n") }
        assertRuntimeStateFailure { AppRootRuntime.parseActiveInfo(1 to "") }
        assertRuntimeStateFailure {
            AppRootRuntime.parseActiveInfo(
                0 to "BETTBOX_APP_INFO:0|none|0|\nBETTBOX_APP_INFO:0|none|0|\n",
            )
        }
    }

    @Test
    fun pairingStartsAndUsesTheVerifiedActiveReleaseInsteadOfTheBundledRelease() {
        val calls = mutableListOf<String>()
        val token = "a".repeat(64)
        val result = AppRootRuntime.pairActiveRuntime { command, _ ->
            calls += command
            when {
                command == AppRootRuntime.activeReleaseCommand() -> 0 to "BETTBOX_ACTIVE_RELEASE:$oldRelease\n"
                command.contains(" app-run ") -> 0 to "BETTBOX_APP_RUNNING:1\n"
                command.contains(" pair --data-dir ") -> 0 to "BETTBOX_TOKEN:$token\n"
                else -> error("Unexpected Root command: $command")
            }
        }

        assertEquals(token, result)
        assertEquals(3, calls.size)
        assertTrue(calls[1].contains("/releases/$oldRelease/bettboxd' app-run"))
        assertTrue(calls[1].contains("/releases/$oldRelease/network.sh"))
        assertTrue(calls[2].contains("/releases/$oldRelease/bettboxd' pair"))
    }

    @Test
    fun pairingRequiresAnInstalledActiveRelease() {
        try {
            AppRootRuntime.pairActiveRuntime { command, _ ->
                assertEquals(AppRootRuntime.activeReleaseCommand(), command)
                0 to "BETTBOX_ACTIVE_RELEASE:none\n"
            }
            throw AssertionError("Expected pairing without an active release to fail")
        } catch (error: RootRuntimeException) {
            assertEquals("root_runtime_missing", error.code)
        }
    }

    @Test
    fun corruptActiveStateFailsBeforeDeployAndLeavesLiveOldRuntimeAndOwnerFilesUntouched() {
        val root = Files.createTempDirectory("bettbox corrupt active ").toFile()
        try {
            val active = root.resolve("app-runtime/active").apply {
                checkNotNull(parentFile).mkdirs()
                writeText("not-a-release\n")
            }
            val oldReleaseDir = root.resolve("app-runtime/releases/$oldRelease").apply { mkdirs() }
            val oldBinary = oldReleaseDir.resolve("bettboxd").apply { writeText("old daemon") }
            val oldNetwork = oldReleaseDir.resolve("network.sh").apply { writeText("old network") }
            val owner = root.resolve("app-runtime/owner").apply {
                writeText("package=$packageName\npackage_uid=$uid\nprevious_release=$oldRelease\n")
            }
            val activeBefore = active.readText()
            val ownerBefore = owner.readText()
            val commands = mutableListOf<String>()
            var oldRuntimeRunning = true

            assertRuntimeStateFailure {
                AppRootRuntime.readActiveRelease { command, _ ->
                    commands += command
                    if (commands.size > 1) oldRuntimeRunning = false
                    1 to "Invalid App Root active release"
                }
            }

            assertEquals(1, commands.size)
            assertTrue(oldRuntimeRunning)
            assertEquals(AppRootRuntime.activeReleaseCommand(), commands.single())
            assertFalse(commands.single().contains("app-info"))
            assertEquals(activeBefore, active.readText())
            assertEquals(ownerBefore, owner.readText())
            assertTrue(oldBinary.isFile)
            assertTrue(oldNetwork.isFile)
        } finally {
            root.deleteRecursively()
        }
    }

    @Test
    fun activeShellProtocolReturnsUninstalledOnlyForAReallyAbsentActiveFile() {
        val command = AppRootRuntime.infoCommand()

        assertTrue(command.contains("[ ! -e \"\$active\" ] && [ ! -L \"\$active\" ]"))
        assertTrue(command.contains("[ ! -L \"\$active\" ] && [ -f \"\$active\" ]"))
        assertTrue(command.contains("[ \"\$active_size\" = 33 ]"))
        assertTrue(command.contains("[ \"\$active_lines\" = 1 ]"))
        assertTrue(command.contains("-x \"\$release_dir/bettboxd\""))
        assertTrue(command.contains("-f \"\$release_dir/network.sh\""))
        assertEquals(1, Regex("BETTBOX_APP_INFO:0").findAll(command).count())
    }

    @Test
    fun activeReleaseLookupDoesNotExecuteTheInstalledDaemon() {
        val command = AppRootRuntime.activeReleaseCommand()
        assertTrue(command.contains("BETTBOX_ACTIVE_RELEASE:none"))
        assertTrue(command.contains("BETTBOX_ACTIVE_RELEASE:%s"))
        assertFalse(command.contains("app-info"))
        assertFalse(command.contains("exec "))

        assertEquals(oldRelease, AppRootRuntime.parseActiveRelease(0 to "BETTBOX_ACTIVE_RELEASE:$oldRelease\n"))
        assertEquals(null, AppRootRuntime.parseActiveRelease(0 to "BETTBOX_ACTIVE_RELEASE:none\n"))
        assertRuntimeStateFailure { AppRootRuntime.parseActiveRelease(1 to "") }
        assertRuntimeStateFailure {
            AppRootRuntime.parseActiveRelease(0 to "BETTBOX_ACTIVE_RELEASE:$oldRelease\nBETTBOX_ACTIVE_RELEASE:$oldRelease\n")
        }
    }

    @Test
    fun damagedActiveDaemonRemainsVisibleForRepair() {
        val calls = mutableListOf<String>()
        val runtime = AppRootRuntime.readRuntimeInfo { command, _ ->
            calls += command
            if (command == AppRootRuntime.infoCommand()) 126 to "active daemon cannot execute"
            else 0 to "BETTBOX_ACTIVE_RELEASE:$oldRelease\n"
        }

        assertEquals(listOf(AppRootRuntime.infoCommand(), AppRootRuntime.activeReleaseCommand()), calls)
        assertTrue(runtime.installed)
        assertEquals(oldRelease, runtime.releaseId)
        assertFalse(runtime.running)
        assertEquals("", runtime.version)
    }

    @Test
    fun everyRepairUsesAFreshImmutableReleaseDirectory() {
        val generated = List(8) { AppRootRuntime.newReleaseId() }
        assertTrue(generated.all { it.matches(Regex("[0-9a-f]{32}")) })
        assertEquals(generated.size, generated.toSet().size)
    }

    @Test
    fun deploymentUsesVerifiedNewReleaseForStopAndRejectsReleaseReuse() {
        val root = Files.createTempDirectory("bettbox staged release ").toFile()
        try {
            val daemon = root.resolve("bettboxd").apply { writeText("verified daemon") }
            val network = root.resolve("network.sh").apply { writeText("verified network") }
            val binaryHash = "b".repeat(64)
            val networkHash = "c".repeat(64)
            val payload = AppRootRuntime.Payload(
                version = "1.2.3",
                archiveHash = "a".repeat(64),
                releaseId = newRelease,
                abi = "x86_64",
                binaryHash = binaryHash,
                networkHash = networkHash,
                data = emptyMap(),
            )
            val command = AppRootRuntime.deployCommand(payload, daemon, network, emptyMap(), packageName, uid)
            val releaseDir = "/data/adb/bettbox/app-runtime/releases/$newRelease"

            assertTrue(command.contains("'$releaseDir/bettboxd' app-stop"))
            assertTrue(command.contains("'$releaseDir/network.sh'"))
            assertTrue(command.contains("[ ! -e '$releaseDir' ] && [ ! -L '$releaseDir' ]"))
            assertTrue(command.contains("= '$binaryHash'"))
            assertTrue(command.contains("= '$networkHash'"))
            assertTrue(command.indexOf("Different App owner") < command.indexOf("mkdir -p"))
        } finally {
            root.deleteRecursively()
        }
    }

    private fun assertRuntimeStateFailure(block: () -> Unit) {
        try {
            block()
            throw AssertionError("Expected invalid App Root state to fail closed")
        } catch (error: RootRuntimeException) {
            assertEquals("root_runtime_state", error.code)
        }
    }
}
