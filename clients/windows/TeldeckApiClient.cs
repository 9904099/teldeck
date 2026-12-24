using System.Net.Http.Headers;
using System.Text;
using System.Text.Json;

namespace Teldeck.Desktop;

public sealed class TeldeckApiClient : IDisposable
{
    private readonly HttpClient _http;
    public NodeProfile Profile { get; }

    private static readonly JsonSerializerOptions JsonOpts = new()
    {
        PropertyNameCaseInsensitive = true
    };

    public TeldeckApiClient(NodeProfile profile)
    {
        Profile = profile;
        var handler = new HttpClientHandler();
        if (profile.TrustSelfSigned)
        {
            handler.ServerCertificateCustomValidationCallback = (_, _, _, _) => true;
        }
        _http = new HttpClient(handler)
        {
            BaseAddress = new Uri(NormalizeBaseUrl(profile.BaseUrl)),
            Timeout = TimeSpan.FromSeconds(25)
        };
        if (!profile.IsLocal && !string.IsNullOrWhiteSpace(profile.BearerToken))
        {
            _http.DefaultRequestHeaders.Authorization = new AuthenticationHeaderValue("Bearer", profile.BearerToken);
        }
    }

    public static string NormalizeBaseUrl(string raw)
    {
        var url = (raw ?? "").Trim();
        if (!url.StartsWith("http://", StringComparison.OrdinalIgnoreCase) &&
            !url.StartsWith("https://", StringComparison.OrdinalIgnoreCase))
        {
            url = "http://" + url;
        }
        return url.TrimEnd('/') + "/";
    }

    public static async Task<ClaimResponse> ClaimRemoteNodeAsync(string baseUrl, string code, string deviceName, bool trustSelfSigned)
    {
        var handler = new HttpClientHandler();
        if (trustSelfSigned)
            handler.ServerCertificateCustomValidationCallback = (_, _, _, _) => true;
        using var http = new HttpClient(handler)
        {
            BaseAddress = new Uri(NormalizeBaseUrl(baseUrl)),
            Timeout = TimeSpan.FromSeconds(15)
        };
        var payload = JsonSerializer.Serialize(new { code = code.Trim().ToUpperInvariant(), name = deviceName.Trim() });
        using var res = await http.PostAsync("api/device-pairings/claim", new StringContent(payload, Encoding.UTF8, "application/json"));
        var body = await res.Content.ReadAsStringAsync();
        if (!res.IsSuccessStatusCode)
            throw new InvalidOperationException(ExtractError(body, $"关联失败 ({(int)res.StatusCode})"));
        return JsonSerializer.Deserialize<ClaimResponse>(body, JsonOpts) ?? throw new InvalidOperationException("远程节点返回无效响应");
    }

    // ---- Unified Status / Overview / Downloads ----
    public async Task<RemoteNodeSnapshot> GetWorkspaceSnapshotAsync(string? localAccountId)
    {
        if (!Profile.IsLocal)
        {
            return await GetAsync<RemoteNodeSnapshot>("api/remote/node");
        }
        var health = await GetAsync<HealthInfo>("api/health");
        var overview = await GetAsync<DownloadOverview>("api/downloads/overview");
        var dirs = await GetDirectoriesAsync(rootsOnly: true);
        DownloadTuningSettings? tuning = null;
        try { tuning = await GetAsync<DownloadTuningSettings>("api/settings/download"); } catch { }
        AccountState? accState = null;
        if (!string.IsNullOrWhiteSpace(localAccountId))
        {
            try { accState = await GetAsync<AccountState>($"api/accounts/{Uri.EscapeDataString(localAccountId)}/status"); } catch { }
        }
        return new RemoteNodeSnapshot
        {
            NodeName = string.IsNullOrWhiteSpace(health.NodeName) ? Environment.MachineName : health.NodeName,
            Version = health.Version,
            Platform = health.Platform,
            FnOS = dirs.FnOS,
            AllowAnyRoot = dirs.AllowAnyRoot,
            SelectedDirectory = string.IsNullOrEmpty(dirs.Selected) ? dirs.Root : Path.Combine(dirs.Root, dirs.Selected),
            Account = accState,
            Overview = overview,
            DownloadSettings = tuning
        };
    }

    public Task<List<DownloadTaskItem>> GetDownloadsAsync() =>
        GetAsync<List<DownloadTaskItem>>(Profile.IsLocal ? "api/downloads" : "api/remote/downloads");

    public async Task BatchDownloadActionAsync(IEnumerable<string> ids, string action, bool? deleteFiles = null)
    {
        var list = ids.Where(x => !string.IsNullOrWhiteSpace(x)).Distinct().ToList();
        if (list.Count == 0) return;
        string path = Profile.IsLocal ? "api/downloads/actions" : "api/remote/downloads/actions";
        string remoteAction = (!Profile.IsLocal && action == "cancel") ? "stop" : action;
        object payload = deleteFiles.HasValue
            ? new { ids = list, action = remoteAction, delete_files = deleteFiles.Value }
            : new { ids = list, action = remoteAction };
        await PostJsonAsync(path, payload);
    }

    public async Task SingleTaskActionAsync(string taskId, string action)
    {
        if (Profile.IsLocal && (action == "pause" || action == "resume" || action == "cancel" || action == "retry"))
        {
            await PostJsonAsync($"api/downloads/{Uri.EscapeDataString(taskId)}/action", new { action });
            return;
        }
        string mapped = action switch { "resume" => "start", "retry" => "start", "cancel" => "stop", _ => action };
        await BatchDownloadActionAsync(new[] { taskId }, mapped);
    }

    // ---- Chats & Media (Local & Remote Unified) ----
    public Task<List<ChatItem>> GetChatsAsync(string? localAccountId, string query = "")
    {
        var q = string.IsNullOrWhiteSpace(query) ? "" : $"?q={Uri.EscapeDataString(query)}";
        if (!Profile.IsLocal)
            return GetAsync<List<ChatItem>>($"api/remote/chats{q}");
        if (string.IsNullOrWhiteSpace(localAccountId))
            return Task.FromResult(new List<ChatItem>());
        return GetAsync<List<ChatItem>>($"api/accounts/{Uri.EscapeDataString(localAccountId)}/chats{q}");
    }

    public async Task SyncChatsAsync(string? localAccountId)
    {
        if (!Profile.IsLocal)
        {
            await PostJsonAsync("api/remote/chats/sync", new { });
            return;
        }
        if (string.IsNullOrWhiteSpace(localAccountId)) throw new InvalidOperationException("请先在设置中登录并选择 Telegram 账号");
        await PostJsonAsync($"api/accounts/{Uri.EscapeDataString(localAccountId)}/chats/sync", new { });
    }

    public async Task TriggerChatMediaSyncAsync(string? localAccountId, long chatId)
    {
        string path = Profile.IsLocal
            ? $"api/accounts/{Uri.EscapeDataString(localAccountId ?? "")}/chats/{chatId}/media/sync"
            : $"api/remote/chats/{chatId}/media/sync";
        try { await PostJsonAsync(path, new { }); } catch { }
    }

    public Task<MessagePage> GetMessagesAsync(
        string? localAccountId,
        long chatId,
        int limit = 80,
        bool mediaOnly = false,
        bool hideDownloaded = false,
        string query = "")
    {
        var sb = new StringBuilder($"?limit={limit}");
        if (mediaOnly) sb.Append("&media_only=true");
        if (hideDownloaded) sb.Append("&downloaded=false");
        if (!string.IsNullOrWhiteSpace(query)) sb.Append("&q=").Append(Uri.EscapeDataString(query.Trim()));
        string path = Profile.IsLocal
            ? $"api/accounts/{Uri.EscapeDataString(localAccountId ?? "")}/chats/{chatId}/messages{sb}"
            : $"api/remote/chats/{chatId}/messages{sb}";
        return GetAsync<MessagePage>(path);
    }

    public Task<MediaPage> GetMediaAsync(string? localAccountId, long chatId, string query, string mediaType, string downloadedFilter, int offset, int limit)
    {
        var sb = new StringBuilder($"?offset={offset}&limit={limit}");
        if (!string.IsNullOrWhiteSpace(query)) sb.Append("&q=").Append(Uri.EscapeDataString(query));
        if (!string.IsNullOrWhiteSpace(mediaType) && mediaType != "all") sb.Append("&type=").Append(Uri.EscapeDataString(mediaType));
        if (downloadedFilter == "true" || downloadedFilter == "false") sb.Append("&downloaded=").Append(downloadedFilter);
        string path = Profile.IsLocal
            ? $"api/accounts/{Uri.EscapeDataString(localAccountId ?? "")}/chats/{chatId}/media{sb}"
            : $"api/remote/chats/{chatId}/media{sb}";
        return GetAsync<MediaPage>(path);
    }

    public Task<MediaPage> GetMediaMultiChatAsync(
        string? localAccountId,
        IReadOnlyCollection<long>? chatIds,
        string query,
        string mediaType,
        string downloadedFilter,
        int offset,
        int limit)
    {
        if (chatIds != null && chatIds.Count == 1)
        {
            return GetMediaAsync(localAccountId, chatIds.First(), query, mediaType, downloadedFilter, offset, limit);
        }
        var sb = new StringBuilder($"?offset={offset}&limit={limit}");
        if (chatIds != null && chatIds.Count > 1)
            sb.Append("&chats=").Append(string.Join(",", chatIds));
        if (!string.IsNullOrWhiteSpace(query)) sb.Append("&q=").Append(Uri.EscapeDataString(query));
        if (!string.IsNullOrWhiteSpace(mediaType) && mediaType != "all") sb.Append("&type=").Append(Uri.EscapeDataString(mediaType));
        if (downloadedFilter == "true" || downloadedFilter == "false") sb.Append("&downloaded=").Append(downloadedFilter);
        string path = Profile.IsLocal
            ? $"api/accounts/{Uri.EscapeDataString(localAccountId ?? "")}/media{sb}"
            : $"api/remote/media{sb}";
        return GetAsync<MediaPage>(path);
    }

    // ---- Directories (Arbitrary Local Windows Folder + Lazy Remote Folder Tree) ----
    public async Task<DirectoryListResponse> GetDirectoriesAsync(bool rootsOnly = false)
    {
        string q = rootsOnly ? "?mode=roots" : "";
        if (Profile.IsLocal)
            return await GetAsync<DirectoryListResponse>($"api/download-directories{q}");
        return await GetAsync<DirectoryListResponse>($"api/remote/download-directories{q}");
    }

    public Task<DirectoryChildrenResponse> GetDirectoryChildrenAsync(string root, string relPath)
    {
        if (Profile.IsLocal)
            return GetAsync<DirectoryChildrenResponse>($"api/download-directories/children?root={Uri.EscapeDataString(root)}&path={Uri.EscapeDataString(relPath)}");
        return GetAsync<DirectoryChildrenResponse>($"api/remote/download-directories/children?path={Uri.EscapeDataString(relPath)}");
    }

    public async Task CreateSubdirectoryAsync(string root, string relPath)
    {
        if (Profile.IsLocal)
            await PostJsonAsync("api/download-directories", new { root, path = relPath });
        else
            await PostJsonAsync("api/remote/download-directories", new { path = relPath });
    }

    public async Task SelectArbitraryLocalFolderAsync(string fullWindowsPath)
    {
        if (!Profile.IsLocal)
            throw new InvalidOperationException("远程节点请通过远程目录选择器切换子目录");
        await PostJsonAsync("api/download-directories/roots", new { path = fullWindowsPath, select = true, create = true });
    }

    public async Task SelectRemoteSubdirectoryAsync(string relPath)
    {
        await PutJsonAsync("api/remote/download-directories/selection", new { path = relPath });
    }

    // ---- Enqueue Downloads (Single & Batch, Local & Remote) ----
    public async Task<int> EnqueueDownloadsAsync(
        string? localAccountId,
        long chatId,
        List<MediaItem> items,
        string? localFullFolder,
        string? remoteSubDir,
        bool saveAsDefault,
        string? customFileName,
        bool flat,
        bool startPaused,
        bool prioritize)
    {
        if (items.Count == 0) return 0;
        if (Profile.IsLocal)
        {
            if (string.IsNullOrWhiteSpace(localAccountId))
                throw new InvalidOperationException("请先登录本地 Telegram 账号");
            string? targetRoot = null;
            if (!string.IsNullOrWhiteSpace(localFullFolder))
            {
                await PostJsonAsync("api/download-directories/roots", new { path = localFullFolder, select = saveAsDefault, create = true });
                targetRoot = localFullFolder;
            }
            var distinctChats = items.Select(m => m.ChatId != 0 ? m.ChatId : chatId).Distinct().ToList();
            bool multiChat = distinctChats.Count > 1 || (distinctChats.Count == 1 && distinctChats[0] == 0);
            var payload = new Dictionary<string, object?>
            {
                ["flat"] = flat,
                ["start_paused"] = startPaused,
                ["prioritize"] = prioritize,
                ["save_as_default"] = saveAsDefault
            };
            if (multiChat)
            {
                payload["items"] = items.Select(m => new { chat_id = m.ChatId != 0 ? m.ChatId : chatId, message_id = m.MessageId }).ToList();
            }
            else
            {
                payload["message_ids"] = items.Select(m => m.MessageId).ToList();
            }
            if (!string.IsNullOrWhiteSpace(targetRoot))
            {
                payload["root"] = targetRoot;
                payload["directory"] = "";
            }
            if (items.Count == 1 && !string.IsNullOrWhiteSpace(customFileName))
                payload["file_name"] = customFileName.Trim();

            string endpoint = multiChat
                ? $"api/accounts/{Uri.EscapeDataString(localAccountId)}/downloads"
                : $"api/accounts/{Uri.EscapeDataString(localAccountId)}/chats/{distinctChats[0]}/downloads";
            using var doc = await PostJsonForDocAsync(endpoint, payload);
            return doc.RootElement.TryGetProperty("created", out var c) ? c.GetInt32() : items.Count;
        }
        else
        {
            if (saveAsDefault && remoteSubDir != null)
            {
                await SelectRemoteSubdirectoryAsync(remoteSubDir);
            }
            var remoteItems = items.Select(m =>
            {
                long cid = m.ChatId != 0 ? m.ChatId : chatId;
                return new
                {
                    chat_id = cid,
                    message_id = m.MessageId,
                    file_name = m.FileName,
                    expected_size = m.Size,
                    idempotency_key = $"{cid}-{m.MessageId}-{DateTimeOffset.UtcNow.ToUnixTimeMilliseconds()}"
                };
            }).ToList();
            var payload = new Dictionary<string, object?>
            {
                ["items"] = remoteItems,
                ["flat"] = flat,
                ["start_paused"] = startPaused,
                ["prioritize"] = prioritize
            };
            if (remoteSubDir != null) payload["directory"] = remoteSubDir;
            if (items.Count == 1 && !string.IsNullOrWhiteSpace(customFileName)) payload["file_name"] = customFileName.Trim();
            using var doc = await PostJsonForDocAsync("api/remote/downloads", payload);
            return doc.RootElement.TryGetProperty("created", out var c) ? c.GetInt32() : items.Count;
        }
    }

    // ---- Download Performance Tuning (Local & Remote) ----
    public Task<DownloadTuningSettings> GetDownloadSettingsAsync() =>
        GetAsync<DownloadTuningSettings>(Profile.IsLocal ? "api/settings/download" : "api/remote/settings/download");

    public Task<DownloadTuningSettings> SaveDownloadSettingsAsync(DownloadTuningSettings settings) =>
        PutJsonAsync<DownloadTuningSettings>(Profile.IsLocal ? "api/settings/download" : "api/remote/settings/download", settings);

    // ---- Local-Only Telegram Account, Proxy & Pairing Host Management ----
    public Task<List<AccountPublic>> GetLocalAccountsAsync() => GetAsync<List<AccountPublic>>("api/accounts");
    public Task<AccountPublic> SaveLocalAccountAsync(string id, string label, int apiId, string apiHash) =>
        PostJsonAsync<AccountPublic>("api/accounts", new { id, label, api_id = apiId, api_hash = apiHash });
    public Task<AccountState> StartLocalAccountAsync(string id) =>
        PostJsonAsync<AccountState>($"api/accounts/{Uri.EscapeDataString(id)}/start", new { });
    public Task<AccountState> GetLocalAccountStatusAsync(string id) =>
        GetAsync<AccountState>($"api/accounts/{Uri.EscapeDataString(id)}/status");
    public Task<AccountState> StartLocalQrAsync(string id) =>
        PostJsonAsync<AccountState>($"api/accounts/{Uri.EscapeDataString(id)}/qr", new { });
    public Task<byte[]> GetLocalQrPngAsync(string id) =>
        _http.GetByteArrayAsync($"api/accounts/{Uri.EscapeDataString(id)}/qr.png");
    public Task<AccountState> StartLocalPhoneAsync(string id, string phone) =>
        PostJsonAsync<AccountState>($"api/accounts/{Uri.EscapeDataString(id)}/phone", new { phone });
    public Task<AccountState> SubmitLocalCodeAsync(string id, string code) =>
        PostJsonAsync<AccountState>($"api/accounts/{Uri.EscapeDataString(id)}/code", new { code });
    public Task<AccountState> SubmitLocalPasswordAsync(string id, string password) =>
        PostJsonAsync<AccountState>($"api/accounts/{Uri.EscapeDataString(id)}/password", new { password });
    public async Task LogoutLocalAccountAsync(string id) =>
        await DeleteAsync($"api/accounts/{Uri.EscapeDataString(id)}/session");

    public Task<ProxyListEnvelope> GetLocalProxiesAsync() => GetAsync<ProxyListEnvelope>("api/proxies");
    public Task<ProxyViewItem> AddLocalProxyAsync(string label, string proxyUrl) =>
        PostJsonAsync<ProxyViewItem>("api/proxies", new { label, proxy_url = proxyUrl });
    public Task<ProxyListEnvelope> ConnectLocalProxyAsync(string proxyId) =>
        PostEmptyAsync<ProxyListEnvelope>($"api/proxies/{Uri.EscapeDataString(proxyId)}/connect");
    public Task<ProxyListEnvelope> DisconnectLocalProxyItemAsync(string proxyId) =>
        PostEmptyAsync<ProxyListEnvelope>($"api/proxies/{Uri.EscapeDataString(proxyId)}/disconnect");
    public Task<ProxyListEnvelope> DisconnectLocalProxyToDirectAsync() =>
        PostEmptyAsync<ProxyListEnvelope>("api/proxies/direct");
    public Task<ProxyProbeInfo> ProbeLocalProxyAsync(string proxyId) =>
        PostEmptyAsync<ProxyProbeInfo>($"api/proxies/{Uri.EscapeDataString(proxyId)}/test");
    public Task DeleteLocalProxyAsync(string proxyId) => DeleteAsync($"api/proxies/{Uri.EscapeDataString(proxyId)}");

    public Task<PairingResponse> CreateLocalPairingCodeAsync(string accountId) =>
        PostJsonAsync<PairingResponse>("api/device-pairings", new { account_id = accountId });
    public Task<List<PairedDeviceItem>> GetLocalPairedDevicesAsync() =>
        GetAsync<List<PairedDeviceItem>>("api/devices");
    public Task RevokeLocalPairedDeviceAsync(string deviceId) =>
        DeleteAsync($"api/devices/{Uri.EscapeDataString(deviceId)}");

    // ---- Low-level HTTP helpers ----
    private async Task<T> GetAsync<T>(string path)
    {
        using var res = await _http.GetAsync(path);
        var body = await res.Content.ReadAsStringAsync();
        if (!res.IsSuccessStatusCode)
            throw new InvalidOperationException(ExtractError(body, $"请求失败 ({(int)res.StatusCode})"));
        return JsonSerializer.Deserialize<T>(body, JsonOpts) ?? throw new InvalidOperationException("返回数据为空");
    }

    private async Task<T> PostEmptyAsync<T>(string path)
    {
        using var res = await _http.PostAsync(path, content: null);
        var body = await res.Content.ReadAsStringAsync();
        if (!res.IsSuccessStatusCode)
            throw new InvalidOperationException(ExtractError(body, $"操作失败 ({(int)res.StatusCode})"));
        return JsonSerializer.Deserialize<T>(body, JsonOpts) ?? throw new InvalidOperationException("返回数据为空");
    }

    private async Task PostJsonAsync(string path, object payload)
    {
        using var doc = await PostJsonForDocAsync(path, payload);
    }

    private async Task<T> PostJsonAsync<T>(string path, object payload)
    {
        var json = JsonSerializer.Serialize(payload);
        using var res = await _http.PostAsync(path, new StringContent(json, Encoding.UTF8, "application/json"));
        var body = await res.Content.ReadAsStringAsync();
        if (!res.IsSuccessStatusCode)
            throw new InvalidOperationException(ExtractError(body, $"操作失败 ({(int)res.StatusCode})"));
        return JsonSerializer.Deserialize<T>(body, JsonOpts) ?? throw new InvalidOperationException("返回数据为空");
    }

    private async Task<JsonDocument> PostJsonForDocAsync(string path, object payload)
    {
        var json = JsonSerializer.Serialize(payload);
        using var res = await _http.PostAsync(path, new StringContent(json, Encoding.UTF8, "application/json"));
        var body = await res.Content.ReadAsStringAsync();
        if (!res.IsSuccessStatusCode)
            throw new InvalidOperationException(ExtractError(body, $"操作失败 ({(int)res.StatusCode})"));
        return string.IsNullOrWhiteSpace(body) ? JsonDocument.Parse("{}") : JsonDocument.Parse(body);
    }

    private async Task PutJsonAsync(string path, object payload)
    {
        var json = JsonSerializer.Serialize(payload);
        using var res = await _http.PutAsync(path, new StringContent(json, Encoding.UTF8, "application/json"));
        var body = await res.Content.ReadAsStringAsync();
        if (!res.IsSuccessStatusCode)
            throw new InvalidOperationException(ExtractError(body, $"保存失败 ({(int)res.StatusCode})"));
    }

    private async Task<T> PutJsonAsync<T>(string path, object payload)
    {
        var json = JsonSerializer.Serialize(payload);
        using var res = await _http.PutAsync(path, new StringContent(json, Encoding.UTF8, "application/json"));
        var body = await res.Content.ReadAsStringAsync();
        if (!res.IsSuccessStatusCode)
            throw new InvalidOperationException(ExtractError(body, $"保存失败 ({(int)res.StatusCode})"));
        return JsonSerializer.Deserialize<T>(body, JsonOpts) ?? throw new InvalidOperationException("返回数据为空");
    }

    private async Task DeleteAsync(string path)
    {
        using var res = await _http.DeleteAsync(path);
        if (!res.IsSuccessStatusCode)
        {
            var body = await res.Content.ReadAsStringAsync();
            throw new InvalidOperationException(ExtractError(body, $"删除失败 ({(int)res.StatusCode})"));
        }
    }

    private static string ExtractError(string body, string fallback)
    {
        try
        {
            using var doc = JsonDocument.Parse(body);
            if (doc.RootElement.TryGetProperty("error", out var errEl) && errEl.ValueKind == JsonValueKind.String)
                return errEl.GetString() ?? fallback;
        }
        catch { }
        return string.IsNullOrWhiteSpace(body) ? fallback : body.Trim();
    }

    public void Dispose() => _http.Dispose();
}
