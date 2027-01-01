# iogrid Java SDK

Java SDK for [ioGrid](https://iogrid.org). It is not on Maven Central yet: build it from this repository. You need Gradle.

```bash
git clone https://github.com/iogrid/iogrid
cd iogrid/sdks/java
gradle publishToMavenLocal -Psigning.skip=true
```

```kotlin
// build.gradle.kts of your project
repositories {
    mavenLocal()
    mavenCentral()
}
dependencies {
    implementation("com.iogrid:sdk:0.1.0")
}
```

Java 17 or newer. Built on OkHttp 4 and Jackson 2.

## Quick start

One call works today: it opens a VPN connection. You need an [invitation](https://manassa.om/#contact),
a key and the id of your workspace. Both are at [iogrid.org/builds](https://iogrid.org/builds).

```java
import com.iogrid.sdk.IogridClient;
import com.iogrid.sdk.Types;

String apiKey = System.getenv("IOGRID_API_KEY");
var iogrid = IogridClient.builder().apiKey(apiKey).build();

var s = iogrid.requestMobileSession(new Types.RequestMobileSessionRequest(
    System.getenv("IOGRID_CUSTOMER_ID"), // the id of your workspace
    "auto",                              // region
    System.getenv("WG_PUBLIC_KEY"),      // wg genkey | tee private.key | wg pubkey
    apiKey,
    null));
System.out.println(s.peerEndpoint() + " " + s.peerPublicKey() + " " + s.customerInnerCidr());
```

The answer has all that a WireGuard program needs for the connection. 2 GB a month are free. A month without a limit costs 60 GRID;
it is bought in the iPhone app.

## What is not open yet

The other methods are for what cannot be ordered yet, and the server answers them with `404`:

| Methods | State |
|---|---|
| `createWorkload` with `BANDWIDTH`, `DOCKER` or `GPU`, and `getWorkload`, `listWorkloads`, `cancelWorkload`, `streamWorkloadEvents` | refused today |
| `createApiKey`, `listApiKeys`, `deleteApiKey` | not there yet: make and end keys at [iogrid.org/builds](https://iogrid.org/builds) |
| `getUsage`, `getInvoices` | not there yet: see [iogrid.org/balance](https://iogrid.org/balance) |

**Builds of iPhone and Android apps** can be ordered by invitation, with the tool `iogrid` or an API of their own, and
not with this SDK: [how to](../../docs/how-to/submit-ios-build.md).

## Error handling

The SDK throws `IogridException` when the server refuses. Decide by `status()`, not by the text of the message.

```java
import com.iogrid.sdk.IogridException;

try {
    iogrid.requestMobileSession(request);
} catch (IogridException ex) {
    if (ex.status() != 503) throw ex;
    System.out.println("no computer is free in this region: try again in 15 seconds");
}
```

## License

Apache-2.0
