import okhttp3.OkHttpClient;
import okhttp3.Request;
import okhttp3.Response;
import okhttp3.WebSocket;
import okhttp3.WebSocketListener;

import java.io.InputStream;
import java.io.OutputStream;
import java.net.ServerSocket;
import java.net.Socket;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicReference;

/**
 * Mirrors WorkerService.httpClient (connectTimeout=15s, readTimeout=0,
 * writeTimeout=20s, pingInterval=20s) and connects to a TCP server that
 * accepts the connection and never answers the WebSocket upgrade.
 */
public class WsHandshakeHangTest {
    static volatile Socket accepted;

    public static void main(String[] args) throws Exception {
        String mode = args.length > 0 ? args[0] : "app";
        long observeSeconds = args.length > 1 ? Long.parseLong(args[1]) : 8;

        ServerSocket server = new ServerSocket(0);
        int port = server.getLocalPort();
        Thread serverThread = new Thread(() -> {
            try {
                Socket s = server.accept();
                accepted = s;
                // Read the HTTP upgrade request but never respond.
                InputStream in = s.getInputStream();
                byte[] buf = new byte[4096];
                in.read(buf);
                Thread.sleep(600_000);
            } catch (Exception ignored) {
            }
        });
        serverThread.setDaemon(true);
        serverThread.start();

        OkHttpClient.Builder b = new OkHttpClient.Builder()
                .connectTimeout(15, TimeUnit.SECONDS)
                .writeTimeout(20, TimeUnit.SECONDS)
                .pingInterval(20, TimeUnit.SECONDS);
        if (mode.equals("app")) {
            b.readTimeout(0, TimeUnit.MILLISECONDS); // WorkerService.kt line 103
        } else if (mode.equals("read5")) {
            b.readTimeout(5, TimeUnit.SECONDS);
        } else if (mode.equals("call5")) {
            b.readTimeout(0, TimeUnit.MILLISECONDS).callTimeout(5, TimeUnit.SECONDS);
        }
        OkHttpClient client = b.build();

        CountDownLatch done = new CountDownLatch(1);
        AtomicReference<String> event = new AtomicReference<>("NONE");
        long start = System.currentTimeMillis();
        Request request = new Request.Builder()
                .url("http://127.0.0.1:" + port + "/ws/worker")
                .header("Authorization", "Bearer test")
                .build();
        WebSocket ws = client.newWebSocket(request, new WebSocketListener() {
            @Override public void onOpen(WebSocket webSocket, Response response) {
                event.compareAndSet("NONE", "onOpen@" + (System.currentTimeMillis() - start) + "ms");
                done.countDown();
            }
            @Override public void onFailure(WebSocket webSocket, Throwable t, Response response) {
                event.compareAndSet("NONE", "onFailure@" + (System.currentTimeMillis() - start) + "ms: " + t);
                done.countDown();
            }
        });

        boolean finished = done.await(observeSeconds, TimeUnit.SECONDS);
        System.out.println("mode=" + mode + " observe=" + observeSeconds + "s finished=" + finished + " event=" + event.get());
        // In WorkerService, connecting stays true unless onOpen/onFailure is invoked.
        ws.cancel();
        try { if (accepted != null) accepted.close(); } catch (Exception ignored) {}
        server.close();
        System.exit(0);
    }
}
