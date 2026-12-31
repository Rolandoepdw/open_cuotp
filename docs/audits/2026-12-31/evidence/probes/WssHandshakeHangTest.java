import okhttp3.OkHttpClient;
import okhttp3.Request;
import okhttp3.Response;
import okhttp3.WebSocket;
import okhttp3.WebSocketListener;

import javax.net.ssl.SSLContext;
import javax.net.ssl.TrustManager;
import javax.net.ssl.X509TrustManager;
import java.net.ServerSocket;
import java.net.Socket;
import java.security.cert.X509Certificate;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicReference;

/** TLS handshake against a server that accepts TCP and never responds (connectTimeout=2s, readTimeout=0). */
public class WssHandshakeHangTest {
    public static void main(String[] args) throws Exception {
        ServerSocket server = new ServerSocket(0);
        int port = server.getLocalPort();
        Thread t = new Thread(() -> {
            try {
                Socket s = server.accept();
                Thread.sleep(600_000);
            } catch (Exception ignored) {}
        });
        t.setDaemon(true);
        t.start();

        TrustManager[] trustAll = new TrustManager[]{new X509TrustManager() {
            public void checkClientTrusted(X509Certificate[] c, String a) {}
            public void checkServerTrusted(X509Certificate[] c, String a) {}
            public X509Certificate[] getAcceptedIssuers() { return new X509Certificate[0]; }
        }};
        SSLContext sc = SSLContext.getInstance("TLS");
        sc.init(null, trustAll, new java.security.SecureRandom());

        OkHttpClient client = new OkHttpClient.Builder()
                .connectTimeout(2, TimeUnit.SECONDS)
                .readTimeout(0, TimeUnit.MILLISECONDS)
                .writeTimeout(20, TimeUnit.SECONDS)
                .pingInterval(20, TimeUnit.SECONDS)
                .sslSocketFactory(sc.getSocketFactory(), (X509TrustManager) trustAll[0])
                .hostnameVerifier((h, s) -> true)
                .build();

        CountDownLatch done = new CountDownLatch(1);
        AtomicReference<String> ev = new AtomicReference<>("NONE");
        long start = System.currentTimeMillis();
        Request req = new Request.Builder()
                .url("https://127.0.0.1:" + port + "/ws/worker")
                .header("Authorization", "Bearer test")
                .build();
        client.newWebSocket(req, new WebSocketListener() {
            @Override public void onOpen(WebSocket ws, Response r) {
                ev.compareAndSet("NONE", "onOpen@" + (System.currentTimeMillis() - start));
                done.countDown();
            }
            @Override public void onFailure(WebSocket ws, Throwable th, Response r) {
                ev.compareAndSet("NONE", "onFailure@" + (System.currentTimeMillis() - start) + "ms: " + th);
                done.countDown();
            }
        });
        boolean finished = done.await(8, TimeUnit.SECONDS);
        System.out.println("wss tls-stall (connectTimeout=2s, readTimeout=0): finished=" + finished + " event=" + ev.get());
        System.exit(0);
    }
}
