using System.Diagnostics;
using System.Net;
using System.Net.NetworkInformation;
using System.Net.Sockets;
using System.Reflection;
using System.Runtime.InteropServices;

namespace Teldeck.Desktop;

public sealed class LocalEngineHost : IDisposable
{
    private Process? _process;
    private IntPtr _jobHandle;
    public int ActivePort { get; private set; }
    public string BaseUrl => $"http://127.0.0.1:{ActivePort}";
    public bool IsRunning => _process is { HasExited: false };

    public async Task StartOrRestartAsync(DesktopSettings settings)
    {
        Stop();

        var binDir = Path.Combine(DesktopSettings.AppDir, "bin");
        var dataDir = Path.Combine(DesktopSettings.AppDir, "data");
        var downloadDir = settings.LocalDefaultDownloadDir;
        Directory.CreateDirectory(binDir);
        Directory.CreateDirectory(dataDir);
        Directory.CreateDirectory(downloadDir);

        var exePath = ExtractEmbeddedEngine(binDir);
        ActivePort = EnsureAvailablePort(settings.LocalPort);

        var args = new List<string>
        {
            "--listen", $"127.0.0.1:{ActivePort}",
            "--data-dir", dataDir,
            "--download-dir", downloadDir
        };
        if (settings.EnableRemoteHost)
        {
            args.Add("--remote-listen");
            args.Add($"0.0.0.0:{settings.RemoteHostPort}");
        }

        var psi = new ProcessStartInfo
        {
            FileName = exePath,
            UseShellExecute = false,
            CreateNoWindow = true,
            WorkingDirectory = DesktopSettings.AppDir
        };
        foreach (var a in args) psi.ArgumentList.Add(a);

        _process = Process.Start(psi) ?? throw new InvalidOperationException("无法启动内置 Teldeck 下载内核进程。");
        AttachKillOnCloseJob(_process);

        using var http = new HttpClient { Timeout = TimeSpan.FromSeconds(2) };
        for (int i = 0; i < 30; i++)
        {
            if (_process.HasExited)
                throw new InvalidOperationException($"内置下载内核启动后异常退出（退出码 {_process.ExitCode}）。");
            try
            {
                var resp = await http.GetAsync($"{BaseUrl}/api/health");
                if (resp.IsSuccessStatusCode) return;
            }
            catch { }
            await Task.Delay(200);
        }
    }

    private static string ExtractEmbeddedEngine(string binDir)
    {
        var asm = Assembly.GetExecutingAssembly();
        using var stream = asm.GetManifestResourceStream("teldeck-engine.exe");
        var target = Path.Combine(binDir, "teldeck-engine-2.2.2.exe");
        if (stream == null)
        {
            var localFallback = Path.Combine(AppContext.BaseDirectory, "teldeck-engine.exe");
            if (File.Exists(localFallback)) return localFallback;
            throw new FileNotFoundException("未找到内嵌的 teldeck-engine.exe 核心组件。");
        }
        if (File.Exists(target) && new FileInfo(target).Length == stream.Length)
        {
            return target;
        }
        var temp = target + ".tmp";
        using (var fs = File.Create(temp))
        {
            stream.CopyTo(fs);
        }
        try
        {
            File.Move(temp, target, overwrite: true);
            return target;
        }
        catch
        {
            // Another instance may hold target; if it exists with right length, use it.
            try { File.Delete(temp); } catch { }
            if (File.Exists(target)) return target;
            throw;
        }
    }

    private static int EnsureAvailablePort(int preferred)
    {
        try
        {
            using var listener = new TcpListener(IPAddress.Loopback, preferred);
            listener.Start();
            listener.Stop();
            return preferred;
        }
        catch
        {
            using var listener = new TcpListener(IPAddress.Loopback, 0);
            listener.Start();
            int port = ((IPEndPoint)listener.LocalEndpoint).Port;
            listener.Stop();
            return port;
        }
    }

    public static List<string> GetLanRemoteEndpoints(int port)
    {
        var urls = new List<string>();
        try
        {
            foreach (var nic in NetworkInterface.GetAllNetworkInterfaces())
            {
                if (nic.OperationalStatus != OperationalStatus.Up ||
                    nic.NetworkInterfaceType == NetworkInterfaceType.Loopback)
                    continue;
                foreach (var ua in nic.GetIPProperties().UnicastAddresses)
                {
                    if (ua.Address.AddressFamily == AddressFamily.InterNetwork && !IPAddress.IsLoopback(ua.Address))
                    {
                        var ip = ua.Address.ToString();
                        if (!ip.StartsWith("169.254."))
                            urls.Add($"http://{ip}:{port}");
                    }
                }
            }
        }
        catch { }
        return urls;
    }

    public void Stop()
    {
        try
        {
            if (_process is { HasExited: false })
            {
                _process.Kill(entireProcessTree: true);
                _process.WaitForExit(2000);
            }
        }
        catch { }
        finally
        {
            _process?.Dispose();
            _process = null;
        }
    }

    public void Dispose()
    {
        Stop();
        if (_jobHandle != IntPtr.Zero)
        {
            CloseHandle(_jobHandle);
            _jobHandle = IntPtr.Zero;
        }
    }

    private void AttachKillOnCloseJob(Process proc)
    {
        try
        {
            if (_jobHandle == IntPtr.Zero)
            {
                _jobHandle = CreateJobObjectW(IntPtr.Zero, null);
                if (_jobHandle != IntPtr.Zero)
                {
                    var info = new JOBOBJECT_EXTENDED_LIMIT_INFORMATION();
                    info.BasicLimitInformation.LimitFlags = 0x2000; // JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
                    int len = Marshal.SizeOf<JOBOBJECT_EXTENDED_LIMIT_INFORMATION>();
                    IntPtr ptr = Marshal.AllocHGlobal(len);
                    try
                    {
                        Marshal.StructureToPtr(info, ptr, false);
                        SetInformationJobObject(_jobHandle, 9, ptr, (uint)len);
                    }
                    finally
                    {
                        Marshal.FreeHGlobal(ptr);
                    }
                }
            }
            if (_jobHandle != IntPtr.Zero)
            {
                AssignProcessToJobObject(_jobHandle, proc.Handle);
            }
        }
        catch { }
    }

    [DllImport("kernel32.dll", CharSet = CharSet.Unicode)]
    private static extern IntPtr CreateJobObjectW(IntPtr lpJobAttributes, string? lpName);

    [DllImport("kernel32.dll")]
    private static extern bool SetInformationJobObject(IntPtr hJob, int infoType, IntPtr lpJobObjectInfo, uint cbJobObjectInfoLength);

    [DllImport("kernel32.dll")]
    private static extern bool AssignProcessToJobObject(IntPtr hJob, IntPtr hProcess);

    [DllImport("kernel32.dll")]
    private static extern bool CloseHandle(IntPtr hObject);

    [StructLayout(LayoutKind.Sequential)]
    private struct JOBOBJECT_BASIC_LIMIT_INFORMATION
    {
        public long PerProcessUserTimeLimit;
        public long PerJobUserTimeLimit;
        public uint LimitFlags;
        public UIntPtr MinimumWorkingSetSize;
        public UIntPtr MaximumWorkingSetSize;
        public uint ActiveProcessLimit;
        public UIntPtr Affinity;
        public uint PriorityClass;
        public uint SchedulingClass;
    }

    [StructLayout(LayoutKind.Sequential)]
    private struct IO_COUNTERS
    {
        public ulong ReadOperationCount, WriteOperationCount, OtherOperationCount;
        public ulong ReadTransferCount, WriteTransferCount, OtherTransferCount;
    }

    [StructLayout(LayoutKind.Sequential)]
    private struct JOBOBJECT_EXTENDED_LIMIT_INFORMATION
    {
        public JOBOBJECT_BASIC_LIMIT_INFORMATION BasicLimitInformation;
        public IO_COUNTERS IoInfo;
        public UIntPtr ProcessMemoryLimit;
        public UIntPtr JobMemoryLimit;
        public UIntPtr PeakProcessMemoryUsed;
        public UIntPtr PeakJobMemoryUsed;
    }
}
