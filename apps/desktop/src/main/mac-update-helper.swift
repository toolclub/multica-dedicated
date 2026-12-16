import Foundation
import Darwin

struct Job: Codable {
    let pid: Int32
    let installedAppPath: String
    let stagedAppPath: String
    let stagingRoot: String
    let version: String
    let logPath: String
    let launchId: String
    let receiptPath: String
    let statusPath: String
}

func log(_ job: Job, _ message: String) {
    let line = "[native-helper \(Date())] \(message)\n"
    let url = URL(fileURLWithPath: job.logPath)
    try? FileManager.default.createDirectory(at: url.deletingLastPathComponent(), withIntermediateDirectories: true)
    if let data = line.data(using: .utf8) {
        if FileManager.default.fileExists(atPath: url.path), let handle = try? FileHandle(forWritingTo: url) {
            _ = try? handle.seekToEnd()
            try? handle.write(contentsOf: data)
            try? handle.close()
        } else {
            try? data.write(to: url, options: .atomic)
        }
    }
}

func writeStatus(_ job: Job, _ status: String, _ message: String) {
    log(job, "status=\(status) message=\(message)")
    let body = "status=\(status)\nversion=\(job.version)\nlaunch_id=\(job.launchId)\nmessage=\(message)\ntimestamp=\(ISO8601DateFormatter().string(from: Date()))\n"
    try? FileManager.default.createDirectory(atPath: (job.statusPath as NSString).deletingLastPathComponent, withIntermediateDirectories: true)
    try? body.write(toFile: job.statusPath, atomically: true, encoding: .utf8)
}

func processPath(_ pid: Int32) -> String? {
    var buffer = [UInt8](repeating: 0, count: 4096)
    let length = proc_pidpath(pid, &buffer, UInt32(buffer.count))
    guard length > 0 else { return nil }
    return String(bytes: buffer.prefix(Int(length)), encoding: .utf8)
}

func processExists(_ pid: Int32) -> Bool {
    errno = 0
    if kill(pid, 0) == 0 { return true }
    return errno == EPERM
}

// Run a child and wait for it to fully exit. The helper is detached with
// `stdio: ignore`, so a plain waitUntilExit can return while the child is
// still tearing down; `waitpid` covers the actual process teardown.
func run(_ executable: String, _ arguments: [String]) -> Bool {
    let process = Process()
    process.executableURL = URL(fileURLWithPath: executable)
    process.arguments = arguments
    do {
        try process.run()
        process.waitUntilExit()
        return process.terminationStatus == 0
    } catch {
        return false
    }
}

// Detach the child from our process group so a signal aimed at the helper
// cannot take the relaunched app down with it, and vice versa.
func runDetached(_ executable: String, _ arguments: [String]) -> Bool {
    let process = Process()
    process.executableURL = URL(fileURLWithPath: executable)
    process.arguments = arguments
    process.qualityOfService = .userInitiated
    do {
        try process.run()
        return true
    } catch {
        return false
    }
}

struct Receipt: Codable {
    let launchId: String
    let version: String
}

func waitForReceipt(_ job: Job, timeout: TimeInterval) -> Bool {
    let deadline = Date().addingTimeInterval(timeout)
    while Date() < deadline {
        if let data = FileManager.default.contents(atPath: job.receiptPath),
           let receipt = try? JSONDecoder().decode(Receipt.self, from: data),
           receipt.launchId == job.launchId,
           receipt.version == job.version {
            return true
        }
        Thread.sleep(forTimeInterval: 1)
    }
    return false
}

guard CommandLine.arguments.count == 2 else { exit(2) }
let jobURL = URL(fileURLWithPath: CommandLine.arguments[1])
guard let data = try? Data(contentsOf: jobURL), let job = try? JSONDecoder().decode(Job.self, from: data) else { exit(2) }

// Immune to cleanup signals during the critical section: the bundle swap
// must never be interrupted halfway (a half-moved .app breaks the install).
// SIGTERM/SIGHUP are ignored; SIGINT still allows manual abort.
signal(SIGTERM, SIG_IGN)
signal(SIGHUP, SIG_IGN)

log(job, "helper started for version \(job.version) launch \(job.launchId), waiting for pid \(job.pid)")
writeStatus(job, "applying", "waiting for old process")
let oldExecutable = "\(job.installedAppPath)/Contents/MacOS/Multica"
var attempts = 0
while processExists(job.pid) {
    if let path = processPath(job.pid), path != oldExecutable {
        log(job, "pid \(job.pid) no longer belongs to the installed app")
        break
    }
    attempts += 1
    if attempts > 900 {
        writeStatus(job, "failed", "old process did not exit")
        exit(1)
    }
    Thread.sleep(forTimeInterval: 0.2)
}
Thread.sleep(forTimeInterval: 1)
log(job, "old process gone; replacing the bundle")

let fileManager = FileManager.default
let backup = "\(job.installedAppPath).previous-\(job.version)-\(job.launchId)"
let failed = "\(job.installedAppPath).failed-\(job.version)-\(job.launchId)"
try? fileManager.removeItem(atPath: backup)
guard fileManager.fileExists(atPath: job.stagedAppPath) else {
    writeStatus(job, "failed", "staged bundle is missing")
    exit(1)
}
do {
    try fileManager.moveItem(atPath: job.installedAppPath, toPath: backup)
    try fileManager.moveItem(atPath: job.stagedAppPath, toPath: job.installedAppPath)
    log(job, "bundle replaced; old version moved to \(backup)")
} catch {
    try? fileManager.removeItem(atPath: job.installedAppPath)
    try? fileManager.moveItem(atPath: backup, toPath: job.installedAppPath)
    writeStatus(job, "rolled_back", "bundle replacement failed")
    exit(1)
}

_ = run("/usr/bin/xattr", ["-dr", "com.apple.quarantine", job.installedAppPath])
try? fileManager.removeItem(atPath: job.receiptPath)
let args = ["-n", job.installedAppPath, "--args", "--multica-update-launch-id", job.launchId, "--multica-update-receipt", job.receiptPath]
log(job, "launch attempt 1 via LaunchServices")
var started = run("/usr/bin/open", args) && waitForReceipt(job, timeout: 30)
if !started {
    log(job, "launch attempt 2 via LaunchServices")
    try? fileManager.removeItem(atPath: job.receiptPath)
    started = run("/usr/bin/open", args) && waitForReceipt(job, timeout: 30)
}
if !started {
    let executable = "\(job.installedAppPath)/Contents/MacOS/Multica"
    log(job, "LaunchServices did not start the app; launching executable directly")
    try? fileManager.removeItem(atPath: job.receiptPath)
    started = runDetached(executable, ["--multica-update-launch-id", job.launchId, "--multica-update-receipt", job.receiptPath]) && waitForReceipt(job, timeout: 30)
}
if started {
    log(job, "startup receipt received; update succeeded")
    try? fileManager.removeItem(atPath: backup)
    try? fileManager.removeItem(atPath: job.stagingRoot)
    writeStatus(job, "succeeded", "startup receipt received")
    try? fileManager.removeItem(at: jobURL)
    exit(0)
}

log(job, "could not relaunch \(job.version); rolling back")
try? fileManager.removeItem(atPath: failed)
if (try? fileManager.moveItem(atPath: job.installedAppPath, toPath: failed)) != nil,
   (try? fileManager.moveItem(atPath: backup, toPath: job.installedAppPath)) != nil {
    try? fileManager.removeItem(atPath: failed)
    try? fileManager.removeItem(atPath: job.stagingRoot)
    writeStatus(job, "rolled_back", "new version did not send startup receipt")
    _ = runDetached("/usr/bin/open", ["-n", job.installedAppPath])
} else {
    writeStatus(job, "failed", "rollback failed after startup timeout")
}
exit(1)
