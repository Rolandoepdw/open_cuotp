import com.sun.net.httpserver.HttpServer;
import okhttp3.OkHttpClient;
import okhttp3.Request;
import okhttp3.Response;
import okhttp3.WebSocket;
import okhttp3.WebSocketListener;

import java.io.OutputStream;
import java.net.InetSocketAddress;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicReference;

/** Checks what OkHttp WebSocketListener.onFailure receives for HTTP 401/403/200 handshake rejections. */
public class WsRejectTest {
    public static void main(String[] args) throws Exception {
        for (int status : new int[]{401, 403, 500, 200}) {
            HttpServer server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
            server.createContext("/ws/worker", exchange -> {
                byte[] body = "{\"error\":\"x\"}".getBytes();
                exchange.sendResponseHeaders(status, body.length);
                try (OutputStream os = exchange.getResponseBody()) { os.write(body); }
            });
            server.start();
            OkHttpClient client = new OkHttpClient.Builder()
                    .connectTimeout(15, TimeUnit.SECONDS)
                    .readTimeout(0, TimeUnit.MILLISECONDS)
                    .writeTimeout(20, TimeUnit.SECONDS)
                    .pingInterval(20, TimeUnit.SECONDS)
                    .build();
            CountDownLatch done = new CountDownLatch(1);
            AtomicReference<String> ev = new AtomicReference<>("NONE");
            Request req = new Request.Builder()
                    .url("http://127.0.0.1:" + server.getAddress().getPort() + "/ws/worker")
                    .header("Authorization", "Bearer test")
                    .build();
            client.newWebSocket(req, new WebSocketListener() {
                @Override public void onOpen(WebSocket ws, Response response) {
                    ev.compareAndSet("NONE", "onOpen code=" + response.code());
                    done.countDown();
                }
                @Override public void onFailure(WebSocket ws, Throwable t, Response response) {
                    ev.compareAndSet("NONE", "onFailure response=" + (response == null ? "null" : response.code()) + " t=" + t);
                    done.countDown();
                }
            });
            done.await(5, TimeUnit.SECONDS);
            System.out.println("serverStatus=" + status + " -> " + ev.get());
            server.stop(0);
        }
        System.exit(0);
    }
}
