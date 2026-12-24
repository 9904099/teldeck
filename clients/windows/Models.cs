using System.Text.Json;
using System.Text.Json.Serialization;

namespace Teldeck.Desktop;

public sealed class NodeProfile
{
    [JsonPropertyName("id")] public string Id { get; set; } = Guid.NewGuid().ToString("N");
    [JsonPropertyName("name")] public string Name { get; set; } = "";
    [JsonPropertyName("base_url")] public string BaseUrl { get; set; } = "";
    [JsonPropertyName("bearer_token")] public string BearerToken { get; set; } = "";
    [JsonPropertyName("account_id")] public string AccountId { get; set; } = "";
    [JsonPropertyName("platform")] public string Platform { get; set; } = "";
    [JsonPropertyName("trust_self_signed")] public bool TrustSelfSigned { get; set; } = true;
    [JsonIgnore] public bool IsLocal => Id == "local";

    public string DisplayLabel => IsLocal ? $"💻 本机 ({Environment.MachineName})" : $"🌐 远程 · {Name}";
}

public sealed class DesktopSettings
{
    [JsonPropertyName("active_node_id")] public string ActiveNodeId { get; set; } = "local";
    [JsonPropertyName("local_port")] public int LocalPort { get; set; } = 18791;
    [JsonPropertyName("enable_remote_host")] public bool EnableRemoteHost { get; set; } = false;
    [JsonPropertyName("remote_host_port")] public int RemoteHostPort { get; set; } = 18788;
    [JsonPropertyName("local_default_download_dir")] public string LocalDefaultDownloadDir { get; set; } = "";
    [JsonPropertyName("minimize_to_tray")] public bool MinimizeToTray { get; set; } = false;
    [JsonPropertyName("remote_nodes")] public List<NodeProfile> RemoteNodes { get; set; } = new();

    public static string AppDir => Path.Combine(
        Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData),
        "Teldeck");

    public static string ConfigPath => Path.Combine(AppDir, "desktop-settings.json");

    public static DesktopSettings Load()
    {
        try
        {
            if (File.Exists(ConfigPath))
            {
                var json = File.ReadAllText(ConfigPath);
                var cfg = JsonSerializer.Deserialize<DesktopSettings>(json);
                if (cfg != null)
                {
                    EnsureDefaults(cfg);
                    return cfg;
                }
            }
        }
        catch { }
        var fresh = new DesktopSettings();
        EnsureDefaults(fresh);
        return fresh;
    }

    public void Save()
    {
        Directory.CreateDirectory(AppDir);
        var json = JsonSerializer.Serialize(this, new JsonSerializerOptions { WriteIndented = true });
        File.WriteAllText(ConfigPath, json);
    }

    private static void EnsureDefaults(DesktopSettings cfg)
    {
        if (string.IsNullOrWhiteSpace(cfg.LocalDefaultDownloadDir))
        {
            var userProfile = Environment.GetFolderPath(Environment.SpecialFolder.UserProfile);
            cfg.LocalDefaultDownloadDir = Path.Combine(userProfile, "Downloads", "Teldeck");
        }
        if (cfg.LocalPort < 1024 || cfg.LocalPort > 65535) cfg.LocalPort = 18791;
        if (cfg.RemoteHostPort < 1024 || cfg.RemoteHostPort > 65535) cfg.RemoteHostPort = 18788;
        cfg.RemoteNodes ??= new List<NodeProfile>();
    }
}

public sealed class HealthInfo
{
    [JsonPropertyName("status")] public string Status { get; set; } = "";
    [JsonPropertyName("version")] public string Version { get; set; } = "";
    [JsonPropertyName("node_name")] public string NodeName { get; set; } = "";
    [JsonPropertyName("platform")] public string Platform { get; set; } = "";
    [JsonPropertyName("fnos")] public bool FnOS { get; set; }
    [JsonPropertyName("allow_any_root")] public bool AllowAnyRoot { get; set; }
}

public sealed class AccountPublic
{
    [JsonPropertyName("id")] public string Id { get; set; } = "";
    [JsonPropertyName("label")] public string Label { get; set; } = "";
    [JsonPropertyName("api_configured")] public bool ApiConfigured { get; set; }
    [JsonPropertyName("custom_api")] public bool CustomApi { get; set; }
}

public sealed class AccountState
{
    [JsonPropertyName("account_id")] public string AccountId { get; set; } = "";
    [JsonPropertyName("status")] public string Status { get; set; } = "";
    [JsonPropertyName("display_name")] public string DisplayName { get; set; } = "";
    [JsonPropertyName("username")] public string Username { get; set; } = "";
    [JsonPropertyName("user_id")] public long UserId { get; set; }
    [JsonPropertyName("qr_url")] public string QrUrl { get; set; } = "";
    [JsonPropertyName("error")] public string Error { get; set; } = "";
}

public sealed class ChatItem
{
    [JsonPropertyName("id")] public long Id { get; set; }
    [JsonPropertyName("kind")] public string Kind { get; set; } = "";
    [JsonPropertyName("title")] public string Title { get; set; } = "";
    [JsonPropertyName("username")] public string Username { get; set; } = "";
    [JsonPropertyName("archived")] public bool Archived { get; set; }

    public string DisplayTitle => string.IsNullOrWhiteSpace(Title) ? $"会话 #{Id}" : Title;
    public string KindLabel => Kind switch { "channel" => "频道", "group" => "群组", "user" => "私聊", _ => "会话" };
}

public sealed class MessageItem
{
    [JsonPropertyName("id")] public long Id { get; set; }
    [JsonPropertyName("chat_id")] public long ChatId { get; set; }
    [JsonPropertyName("sender_name")] public string SenderName { get; set; } = "";
    [JsonPropertyName("text")] public string Text { get; set; } = "";
    [JsonPropertyName("date")] public DateTime Date { get; set; }
    [JsonPropertyName("media")] public MediaItem? Media { get; set; }
}

public sealed class MessagePage
{
    [JsonPropertyName("items")] public List<MessageItem> Items { get; set; } = new();
    [JsonPropertyName("total")] public int Total { get; set; }
}

public sealed class MediaItem
{
    [JsonPropertyName("account_id")] public string AccountId { get; set; } = "";
    [JsonPropertyName("chat_id")] public long ChatId { get; set; }
    [JsonPropertyName("chat_title")] public string ChatTitle { get; set; } = "";
    [JsonPropertyName("message_id")] public long MessageId { get; set; }
    [JsonPropertyName("file_name")] public string FileName { get; set; } = "";
    [JsonPropertyName("mime_type")] public string MimeType { get; set; } = "";
    [JsonPropertyName("media_type")] public string MediaType { get; set; } = "";
    [JsonPropertyName("size")] public long Size { get; set; }
    [JsonPropertyName("date")] public DateTime Date { get; set; }
    [JsonPropertyName("downloaded")] public bool Downloaded { get; set; }

    public string DisplayName => string.IsNullOrWhiteSpace(FileName) ? $"message-{MessageId}.bin" : FileName;
    public string UniqueKey => $"{ChatId}:{MessageId}";
}

public sealed class MediaPage
{
    [JsonPropertyName("items")] public List<MediaItem> Items { get; set; } = new();
    [JsonPropertyName("total")] public int Total { get; set; }
}

public sealed class DownloadTaskItem
{
    [JsonPropertyName("id")] public string Id { get; set; } = "";
    [JsonPropertyName("account_id")] public string AccountId { get; set; } = "";
    [JsonPropertyName("chat_id")] public long ChatId { get; set; }
    [JsonPropertyName("message_id")] public long MessageId { get; set; }
    [JsonPropertyName("file_name")] public string FileName { get; set; } = "";
    [JsonPropertyName("target_path")] public string TargetPath { get; set; } = "";
    [JsonPropertyName("expected_size")] public long ExpectedSize { get; set; }
    [JsonPropertyName("downloaded_bytes")] public long DownloadedBytes { get; set; }
    [JsonPropertyName("status")] public string Status { get; set; } = "";
    [JsonPropertyName("speed_bps")] public double SpeedBps { get; set; }
    [JsonPropertyName("eta_seconds")] public long EtaSeconds { get; set; }
    [JsonPropertyName("last_error")] public string LastError { get; set; } = "";
    [JsonPropertyName("updated_at")] public DateTime UpdatedAt { get; set; }

    public double ProgressRatio => ExpectedSize > 0 ? Math.Clamp((double)DownloadedBytes / ExpectedSize, 0.0, 1.0) : (Status == "completed" ? 1.0 : 0.0);
}

public sealed class DownloadOverview
{
    [JsonPropertyName("counts")] public Dictionary<string, int> Counts { get; set; } = new();
    [JsonPropertyName("total_speed_bps")] public double TotalSpeedBps { get; set; }
    [JsonPropertyName("disk_free_bytes")] public ulong DiskFreeBytes { get; set; }
    [JsonPropertyName("disk_total_bytes")] public ulong DiskTotalBytes { get; set; }
}

public sealed class DirectoryListResponse
{
    [JsonPropertyName("selected")] public string Selected { get; set; } = "";
    [JsonPropertyName("directories")] public List<string> Directories { get; set; } = new();
    [JsonPropertyName("root")] public string Root { get; set; } = "";
    [JsonPropertyName("roots")] public List<string> Roots { get; set; } = new();
    [JsonPropertyName("fnos")] public bool FnOS { get; set; }
    [JsonPropertyName("allow_any_root")] public bool AllowAnyRoot { get; set; }
}

public sealed class DirectoryEntryItem
{
    [JsonPropertyName("name")] public string Name { get; set; } = "";
    [JsonPropertyName("path")] public string Path { get; set; } = "";
    [JsonPropertyName("has_children")] public bool HasChildren { get; set; }
    [JsonPropertyName("writable")] public bool Writable { get; set; } = true;
}

public sealed class DirectoryChildrenResponse
{
    [JsonPropertyName("root")] public string Root { get; set; } = "";
    [JsonPropertyName("path")] public string Path { get; set; } = "";
    [JsonPropertyName("writable")] public bool Writable { get; set; } = true;
    [JsonPropertyName("items")] public List<DirectoryEntryItem> Items { get; set; } = new();
}

// Matches Go scheduler.Settings JSON tags: max_concurrent, parallel_chunks, speed_limit
public sealed class DownloadTuningSettings
{
    [JsonPropertyName("max_concurrent")] public int MaxConcurrent { get; set; } = 2;
    [JsonPropertyName("parallel_chunks")] public int Parallel { get; set; } = 4;
    [JsonPropertyName("speed_limit")] public long GlobalSpeedLimit { get; set; } = 0;
}

public sealed class ProxyProbeInfo
{
    [JsonPropertyName("ok")] public bool Ok { get; set; }
    [JsonPropertyName("latency_ms")] public long LatencyMs { get; set; }
    [JsonPropertyName("error")] public string Error { get; set; } = "";
    [JsonPropertyName("checked_at")] public string CheckedAt { get; set; } = "";
}

// Matches Go tgclient.ProxyView & ApplicationProxyView
public sealed class ProxyViewItem
{
    [JsonPropertyName("id")] public string Id { get; set; } = "";
    [JsonPropertyName("label")] public string Label { get; set; } = "";
    [JsonPropertyName("address")] public string Address { get; set; } = "";
    [JsonPropertyName("active")] public bool Active { get; set; }
    [JsonPropertyName("state")] public string State { get; set; } = "";
    [JsonPropertyName("checked_at")] public string CheckedAt { get; set; } = "";
    [JsonPropertyName("probe")] public ProxyProbeInfo? Probe { get; set; }
}

public sealed class ProxyListEnvelope
{
    [JsonPropertyName("items")] public List<ProxyViewItem> Items { get; set; } = new();
    [JsonPropertyName("state")] public string State { get; set; } = "direct";
    [JsonPropertyName("active_proxy_id")] public string ActiveProxyId { get; set; } = "";
    [JsonPropertyName("direct_probe")] public ProxyProbeInfo? DirectProbe { get; set; }
}

public sealed class PairingResponse
{
    [JsonPropertyName("code")] public string Code { get; set; } = "";
    [JsonPropertyName("account_id")] public string AccountId { get; set; } = "";
    [JsonPropertyName("node_name")] public string NodeName { get; set; } = "";
    [JsonPropertyName("expires_at")] public DateTime ExpiresAt { get; set; }
}

public sealed class PairedDeviceItem
{
    [JsonPropertyName("id")] public string Id { get; set; } = "";
    [JsonPropertyName("name")] public string Name { get; set; } = "";
    [JsonPropertyName("account_id")] public string AccountId { get; set; } = "";
    [JsonPropertyName("created_at")] public DateTime CreatedAt { get; set; }
    [JsonPropertyName("last_seen")] public DateTime LastSeen { get; set; }
}

public sealed class ClaimResponse
{
    [JsonPropertyName("token")] public string Token { get; set; } = "";
    [JsonPropertyName("node_name")] public string NodeName { get; set; } = "";
    [JsonPropertyName("account_id")] public string AccountId { get; set; } = "";
    [JsonPropertyName("platform")] public string Platform { get; set; } = "";
    [JsonPropertyName("device")] public PairedDeviceItem? Device { get; set; }
}

public sealed class RemoteNodeSnapshot
{
    [JsonPropertyName("node_name")] public string NodeName { get; set; } = "";
    [JsonPropertyName("version")] public string Version { get; set; } = "";
    [JsonPropertyName("platform")] public string Platform { get; set; } = "";
    [JsonPropertyName("fnos")] public bool FnOS { get; set; }
    [JsonPropertyName("allow_any_root")] public bool AllowAnyRoot { get; set; }
    [JsonPropertyName("selected_directory")] public string SelectedDirectory { get; set; } = "";
    [JsonPropertyName("account")] public AccountState? Account { get; set; }
    [JsonPropertyName("overview")] public DownloadOverview? Overview { get; set; }
    [JsonPropertyName("download_settings")] public DownloadTuningSettings? DownloadSettings { get; set; }
}

public static class Formatters
{
    public static string Bytes(double bytes)
    {
        if (bytes <= 0) return "0 B";
        string[] units = { "B", "KiB", "MiB", "GiB", "TiB" };
        int i = 0;
        while (bytes >= 1024 && i < units.Length - 1) { bytes /= 1024; i++; }
        return i == 0 ? $"{bytes:0} {units[i]}" : $"{bytes:0.0} {units[i]}";
    }

    public static string Speed(double bps) => bps <= 0 ? "0 B/s" : $"{Bytes(bps)}/s";

    public static string Eta(long seconds)
    {
        if (seconds <= 0) return "";
        if (seconds < 60) return $"剩余 {seconds}s";
        if (seconds < 3600) return $"剩余 {seconds / 60}m{seconds % 60:00}s";
        return $"剩余 {seconds / 3600}h{(seconds % 3600) / 60:00}m";
    }

    public static string StatusText(string status) => status switch
    {
        "running" => "下载中",
        "queued" => "排队中",
        "paused" => "已暂停",
        "completed" => "已完成",
        "retry_wait" => "等待重试",
        "network_wait" => "等待网络",
        "failed" => "下载失败",
        "canceled" => "已取消",
        "blocked_source_changed" => "源文件已变更",
        _ => status
    };
}
