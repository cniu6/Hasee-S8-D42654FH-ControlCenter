using System;
using System.Management;
using System.Text;

// GmwmiCli: Minimal auditable bridge for root\wmi:RW_GMWMI and GMC_WMIEvent.
// Supports:
//   read              -> print 32-byte BufferBytes hex
//   write <64hex>     -> write 32-byte BufferBytes
//   xfer <64hex>      -> write then immediately read back 32-byte BufferBytes hex
//   info              -> print InstanceName, Active, BufferBytes
//   events            -> stream GMC_WMIEvent payloads as hex lines until killed
internal static class Program
{
    private const string WmiNamespace = @"root\wmi";
    private const string WmiClass = "RW_GMWMI";
    private const string WmiEventClass = "GMC_WMIEvent";
    private const int BufferSize = 32;

    private static byte[] ReadBuffer()
    {
        ManagementScope scope = new ManagementScope(WmiNamespace);
        using (ManagementObjectSearcher searcher = new ManagementObjectSearcher(scope, new SelectQuery(WmiClass)))
        {
            foreach (ManagementObject mo in searcher.Get())
            {
                byte[] bytes = mo["BufferBytes"] as byte[];
                if (bytes == null || bytes.Length != BufferSize)
                    throw new Exception("BufferBytes missing or not " + BufferSize + " bytes");
                byte[] copy = new byte[BufferSize];
                Buffer.BlockCopy(bytes, 0, copy, 0, BufferSize);
                return copy;
            }
        }
        throw new Exception("RW_GMWMI instance not found");
    }

    private static void WriteBuffer(byte[] buffer)
    {
        if (buffer == null || buffer.Length != BufferSize)
            throw new Exception("buffer must be " + BufferSize + " bytes");
        ManagementScope scope = new ManagementScope(WmiNamespace);
        using (ManagementObjectSearcher searcher = new ManagementObjectSearcher(scope, new SelectQuery(WmiClass)))
        {
            foreach (ManagementObject mo in searcher.Get())
            {
                mo.SetPropertyValue("BufferBytes", buffer);
                mo.Put();
                return;
            }
        }
        throw new Exception("RW_GMWMI instance not found");
    }

    private static string ToHex(byte[] data)
    {
        if (data == null) return "";
        StringBuilder sb = new StringBuilder(data.Length * 2);
        for (int i = 0; i < data.Length; i++) sb.Append(data[i].ToString("x2"));
        return sb.ToString();
    }

    private static byte[] FromHex(string hex)
    {
        hex = (hex ?? "").Trim();
        if (hex.Length != BufferSize * 2)
            throw new Exception("hex must be " + (BufferSize * 2) + " chars");
        byte[] data = new byte[BufferSize];
        for (int i = 0; i < BufferSize; i++)
            data[i] = Convert.ToByte(hex.Substring(i * 2, 2), 16);
        return data;
    }

    private static byte[] ExtractEventBytes(ManagementBaseObject ev)
    {
        string[] preferred = new string[] { "EventDetail", "evBytes", "Bytes", "Data" };
        for (int i = 0; i < preferred.Length; i++)
        {
            foreach (PropertyData pd in ev.Properties)
            {
                if (string.Equals(pd.Name, preferred[i], StringComparison.OrdinalIgnoreCase))
                {
                    byte[] b = pd.Value as byte[];
                    if (b != null && b.Length > 0)
                        return b;
                }
            }
        }
        foreach (PropertyData pd in ev.Properties)
        {
            if (string.Equals(pd.Name, "SECURITY_DESCRIPTOR", StringComparison.OrdinalIgnoreCase))
                continue;
            byte[] b = pd.Value as byte[];
            if (b != null && b.Length > 0)
                return b;
        }
        return null;
    }

    private static int WatchEvents()
    {
        ManagementScope scope = new ManagementScope(WmiNamespace);
        WqlEventQuery query = new WqlEventQuery("SELECT * FROM " + WmiEventClass);
        using (ManagementEventWatcher watcher = new ManagementEventWatcher(scope, query))
        {
            watcher.EventArrived += delegate(object sender, EventArrivedEventArgs e)
            {
                try
                {
                    byte[] bytes = ExtractEventBytes(e.NewEvent);
                    if (bytes == null || bytes.Length == 0)
                        return;
                    Console.WriteLine(DateTime.Now.ToString("HH:mm:ss.fff") + " " + ToHex(bytes));
                    Console.Out.Flush();
                }
                catch (Exception ex)
                {
                    Console.Error.WriteLine("event-err: " + ex.Message);
                    Console.Error.Flush();
                }
            };
            watcher.Start();
            Console.WriteLine("READY");
            Console.Out.Flush();
            Console.ReadLine();
            watcher.Stop();
        }
        return 0;
    }

    private static int Serve()
    {
        ManagementScope scope = new ManagementScope(WmiNamespace);
        ManagementObject cachedMo = null;
        Action resetMo = delegate {
            if (cachedMo != null) { try { cachedMo.Dispose(); } catch { } cachedMo = null; }
        };
        Func<ManagementObject> getMo = delegate {
            if (cachedMo == null)
            {
                using (ManagementObjectSearcher searcher = new ManagementObjectSearcher(scope, new SelectQuery(WmiClass)))
                {
                    foreach (ManagementObject mo in searcher.Get())
                    {
                        cachedMo = mo;
                        break;
                    }
                }
                if (cachedMo == null) throw new Exception("RW_GMWMI instance not found");
            }
            return cachedMo;
        };

        Console.WriteLine("READY");
        Console.Out.Flush();
        string line;
        while ((line = Console.ReadLine()) != null)
        {
            line = line.Trim();
            if (line.Length == 0) continue;
            if (line == "quit") break;

            bool ok = false;
            string reply = "";
            for (int attempt = 0; attempt < 2 && !ok; attempt++)
            {
                try
                {
                    ManagementObject mo = getMo();
                    if (line == "read")
                    {
                        mo.Get();
                        byte[] bytes = mo["BufferBytes"] as byte[];
                        if (bytes == null || bytes.Length != BufferSize)
                            throw new Exception("BufferBytes missing or invalid");
                        reply = "OK " + ToHex(bytes);
                        ok = true;
                    }
                    else if (line.StartsWith("xfer "))
                    {
                        byte[] data = FromHex(line.Substring(5));
                        mo.SetPropertyValue("BufferBytes", data);
                        mo.Put();
                        mo.Get();
                        byte[] bytes = mo["BufferBytes"] as byte[];
                        if (bytes == null || bytes.Length != BufferSize)
                            throw new Exception("BufferBytes missing or invalid");
                        reply = "OK " + ToHex(bytes);
                        ok = true;
                    }
                    else
                    {
                        reply = "ERR unknown command";
                        ok = true;
                    }
                }
                catch (Exception ex)
                {
                    resetMo();
                    if (attempt == 1)
                    {
                        string msg = (ex.Message ?? "error").Replace('\r', ' ').Replace('\n', ' ');
                        reply = "ERR " + msg;
                    }
                }
            }
            Console.WriteLine(reply);
            Console.Out.Flush();
        }
        resetMo();
        return 0;
    }

    private static int Main(string[] args)
    {
        try
        {
            if (args.Length == 1 && args[0] == "serve") return Serve();
            if (args.Length == 1 && args[0] == "read") { Console.WriteLine(ToHex(ReadBuffer())); return 0; }
            if (args.Length == 2 && args[0] == "write") { WriteBuffer(FromHex(args[1])); return 0; }
            if (args.Length == 2 && args[0] == "xfer") { WriteBuffer(FromHex(args[1])); Console.WriteLine(ToHex(ReadBuffer())); return 0; }
            if (args.Length == 1 && args[0] == "info")
            {
                ManagementScope scope = new ManagementScope(WmiNamespace);
                using (ManagementObjectSearcher searcher = new ManagementObjectSearcher(scope, new SelectQuery(WmiClass)))
                {
                    foreach (ManagementObject mo in searcher.Get())
                    {
                        Console.WriteLine("InstanceName=" + mo["InstanceName"]);
                        Console.WriteLine("Active=" + mo["Active"]);
                        Console.WriteLine("BufferBytes=" + ToHex(mo["BufferBytes"] as byte[]));
                        return 0;
                    }
                }
                Console.Error.WriteLine("error: RW_GMWMI instance not found");
                return 1;
            }
            if (args.Length == 1 && args[0] == "events") return WatchEvents();
            Console.Error.WriteLine("usage: GmwmiCli read | write <64hex> | xfer <64hex> | info | events");
            return 2;
        }
        catch (Exception ex)
        {
            Console.Error.WriteLine("error: " + ex.Message);
            return 1;
        }
    }
}
