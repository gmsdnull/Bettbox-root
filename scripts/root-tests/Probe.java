package com.appshub.bettbox.rootprobe;

import android.app.Activity;
import android.app.Instrumentation;
import android.os.Bundle;
import android.os.Process;
import java.io.*;
import java.net.*;
import java.nio.charset.StandardCharsets;
import java.util.Arrays;

/** Each case opens fresh sockets as an ordinary, separately installed Android app. */
public final class Probe extends Instrumentation {
    private String cases;
    private String tag;

    @Override public void onCreate(Bundle args) {
        super.onCreate(args);
        cases = args == null ? null : args.getString("cases");
        tag = "p" + Long.toUnsignedString(System.nanoTime(), 36);
        start();
    }

    @Override public void onStart() {
        boolean okay = true;
        StringBuilder out = new StringBuilder("\nuid=" + Process.myUid() + " nonce=" + tag + "\n");
        if (cases == null) cases = "tcp4,udp4,dnsUdp,dnsTcp,systemDns,tcp6,udp6";
        for (String c : cases.split(",")) {
            try {
                switch (c) {
                    case "tcp4": http("203.0.113.9"); break;
                    case "tcp6": http("2001:db8::9"); break;
                    case "direct": http("127.0.0.1"); break;
                    case "udp4": udp("203.0.113.9"); break;
                    case "udp6": udp("2001:db8::9"); break;
                    case "dnsUdp": dns(false, "203.0.113.53"); break;
                    case "dnsTcp": dns(true, "203.0.113.53"); break;
                    case "dns6": dns(false, "2001:db8::53"); break;
                    case "systemDns":
                        if (!InetAddress.getByName("system-" + tag + ".bettbox.test").getHostAddress().equals("203.0.113.9")) {
                            throw new IOException("unexpected system resolver answer");
                        }
                        break;
                    case "noCapture":
                        try { http("203.0.113.9"); }
                        catch (IOException expected) { break; }
                        throw new AssertionError("proxy still reached the fixture");
                    default: throw new IOException("unknown case");
                }
                out.append(c).append(" PASS\n");
            } catch (Exception | AssertionError e) {
                okay = false;
                out.append(c).append(" FAIL ").append(e.getClass().getSimpleName()).append(": ").append(e.getMessage()).append("\n");
            }
        }
        Bundle result = new Bundle();
        result.putString("stream", out.toString());
        finish(okay ? Activity.RESULT_OK : Activity.RESULT_CANCELED, result);
    }

    private void http(String address) throws IOException {
        try (Socket s = new Socket(Proxy.NO_PROXY)) {
            s.connect(new InetSocketAddress(address, 18081), 3200);
            s.setSoTimeout(3200);
            s.getOutputStream().write(("GET /" + tag + " HTTP/1.0\r\nHost: fixture\r\n\r\n").getBytes(StandardCharsets.US_ASCII));
            ByteArrayOutputStream data = new ByteArrayOutputStream();
            byte[] b = new byte[1024]; int n;
            while ((n = s.getInputStream().read(b)) != -1 && data.size() < 4096) data.write(b, 0, n);
            if (!data.toString("US-ASCII").contains("bettbox-fixture-ok")) throw new IOException("unexpected HTTP response");
        }
    }

    private byte[] exchange(String ip, int port, byte[] request) throws IOException {
        try (DatagramSocket s = new DatagramSocket()) {
            s.connect(InetAddress.getByName(ip), port);
            s.setSoTimeout(3200);
            s.send(new DatagramPacket(request, request.length));
            byte[] b = new byte[4096];
            DatagramPacket packet = new DatagramPacket(b, b.length);
            s.receive(packet);
            return Arrays.copyOf(b, packet.getLength());
        }
    }

    private void udp(String ip) throws IOException {
        byte[] b = exchange(ip, 18084, tag.getBytes(StandardCharsets.US_ASCII));
        if (!new String(b, StandardCharsets.US_ASCII).equals("bbx-udp:" + tag)) throw new IOException("unexpected UDP response");
    }

    private void dns(boolean tcp, String server) throws IOException {
        ByteArrayOutputStream bytes = new ByteArrayOutputStream();
        DataOutputStream d = new DataOutputStream(bytes);
        d.writeShort(0xB701); d.writeShort(0x0100); d.writeShort(1);
        d.writeShort(0); d.writeShort(0); d.writeShort(0);
        for (String p : ((tcp ? "tcp-" : "udp-") + tag + ".bettbox.test").split("\\.")) {
            d.writeByte(p.length()); d.write(p.getBytes(StandardCharsets.US_ASCII));
        }
        d.writeByte(0); d.writeShort(1); d.writeShort(1);
        byte[] q = bytes.toByteArray();
        byte[] r;
        if (!tcp) r = exchange(server, 53, q);
        else try (Socket s = new Socket(Proxy.NO_PROXY)) {
            s.connect(new InetSocketAddress(server, 53), 3200); s.setSoTimeout(3200);
            DataOutputStream out = new DataOutputStream(s.getOutputStream());
            out.writeShort(q.length); out.write(q);
            DataInputStream in = new DataInputStream(s.getInputStream());
            int n = in.readUnsignedShort(); if (n < 12 || n > 4096) throw new IOException("DNS frame size");
            r = new byte[n]; in.readFully(r);
        }
        int n = r.length;
        if (n < 20 || r[0] != (byte)0xB7 || r[1] != 1 || r[7] == 0 || r[n-4] != (byte)203 || r[n-3] != 0 || r[n-2] != 113 || r[n-1] != 9) {
            throw new IOException("missing controlled DNS answer");
        }
    }
}
