---
title: Gateway
---

# Gateway

The Gateway service serves as the unified entrance of HTTP requests for SP, providing a standardized `HTTP RESTful API` for application programming.
If you are interested in the HTTP Restful API, we invite you to the [following page](../../../../docs/api/storage-provider-rest/README.md).

## Overview

<div align="center"><img src="https://raw.githubusercontent.com/mocachain/moca-docs/main/static/asset/06-gateway.jpg" width="500" height="100" /></div>

<div style={{textAlign:'center'}}><i>Gateway Architecture</i></div>

### Authorization Checker

Gateway provides unified authorization for each HTTP request from the fowllowing three aspects:

- Verifies the signature of request to ensure that the request has not been tampered with.
- Checks the authorization to ensure the corresponding account has permissions on resources.
- Checks the object state and payment account state to ensure the object is sealed and the payment account is active.

#### Signed request replay protection

Authenticated requests may include `X-Gnfd-Nonce`. The nonce must be exactly 32 hexadecimal characters (16 bytes, in either case). After signature verification, the gateway atomically claims the normalized account/nonce pair in the shared SPDB and keeps its Unix expiry, which must lie within the next 7 days: a request whose expiry has passed claims nothing and is rejected. A duplicate claim returns the replay error; an SPDB error fails closed with a server error. A request whose signature verified and that fails these checks is refused, even a read of a public object. The gateway removes expired claims hourly.

`Gateway.RequireAuthNonce` is an optional rollout switch. When it is false, authenticated requests without a nonce remain compatible; when it is true, nonce-less authenticated requests are rejected. Deploy the server and clients that send nonces before enabling the switch. Reusable pre-signed GET URLs remain an explicit exception: their nonce-less query-parameter authentication path is unchanged. A pre-signed URL carrying a nonce is single-use, for a public object too: the gateway authenticates the URL before it considers the public read, its nonce and expiry are taken from the signed query parameters, and conflicting headers cannot replace them. A pre-signed URL that does not verify is treated as an anonymous request.

### Timeouts

Three optional settings in the `[Gateway]` section, in seconds, end connections that do not move:

- `ReadHeaderTimeout` (default 10): time for the headers of a request.
- `TransferTimeout` (default 180): time for each 64 KiB of an upload or a download. A slow transfer that keeps moving has no total limit, and the time that the storage provider itself needs does not count. Socket buffers pass a download on in steps of 1 to 2 MB, so a value of 60 already ends downloads below 15 to 30 KB/s.
- `IdleTimeout` (default 120): time that a connection stays open between two requests. Keep it above the time that a proxy in front of the gateway keeps its connections, or the proxy may use a connection that is just being closed.

A proxy in front has its own limits. Traefik 3, for example, ends every request that takes longer than 60 seconds to arrive, unless `respondingTimeouts.readTimeout` of its entry point is raised.

### Request Router

Based on the specific request type, it is routed to the corresponding backend microservice.

### Flow Control

Based on the flow control configuration policies, flow control will be performed to provide higher-quality services and avoid service overload.

### Load Balancer(LB)

In the future, when routing traffic to backend microservices in SP, SP Gateway would use LB to do this. LB is a method of distributing API request traffic across multiple upstream services. LB improves overall system responsiveness and reduces failures by preventing overloading of individual resources.

### Middleware

SP Gateway uses middleware to collect metrics, logging, register metadata and so on.

### Universal Endpoint

We implement the Universal Endpoint according to [Moca Whitepaper Universal Endpoint](https://github.com/mocachain/moca-whitepaper/blob/main/part3.md#231-universal-endpoint).

All objects can be identified and accessed via a universal path: moca://<bucket_name><object_name>?[parameter]*

Explanation:

- The beginning identifier `moca://` is mandatory and cannot be changed..
- `bucket_name` is the bucket name of the object and is mandatory.
- `object_name` is the name of the object and is mandatory.
- The parameter is an optional list of key-value pairs that provide additional information for the URI.

Each SP will register multiple endpoints to access their services, e.g. "SP1" may ask their users to download objects via `https://devnet-sp1.mocachain.org/download`.
And the full download RESTful API would be like: `https://devnet-sp1.mocachain.org/download/mybucket/myobject.jpg`.

Universal Endpoint supports using any valid endpoint for any SP, and automatically redirects to the correct endpoint containing the object for downloading.

For instance, when users access a testnet endpoint `devnet-sp1.mocachain.org` of SP1, the request URL will be: `https://devnet-sp1.mocachain.org/download/mybucket/myobject.jpg`. Universal Endpoint will find the correct endpoint for myobject.jpg, here SP3, and redirect the user to: `https://devnet-sp3.mocachain.org/download/mybucket/myobject.jpg` and download the file.

<div align="center"><img src="https://raw.githubusercontent.com/mocachain/moca-docs/main/static/asset/501-SP-Gateway-Universal-Endpoint.png" width="500" height="100" /></div>

<div style={{textAlign:'center'}}><i>Universal Endpoint Logic Flow</i></div>

Universal Endpoint works on the SP's own host name. On the host name of a bucket, such as `https://mybucket.devnet-sp1.mocachain.org`, every path is the name of an object in that bucket.

#### Download File

If you want to download a file using Universal Endpoint, downloading URL is like: `https://devnet-sp1.mocachain.org/download/mybucket/myobject.jpg`. This is enforced by adding this Content-Type to HTTP headers:

```text
Content-Disposition=attachment
```

#### View File

If you want to view a file using Universal Endpoint, viewing url is like: `https://devnet-sp1.mocachain.org/view/mybucket/myobject.jpg`. This is enforced by adding this Content-Type to HTTP headers:

```text
Content-Disposition=inline
```

#### Public File Access

Public files can be downloaded/viewed with the following points to notice:

1. Downloader/Viewer's quota will not be deducted, but the object owner's quota will be deducted per `download or view`.
2. If a file's public or private status is not specified, its accessibility as a public or private file is determined by the status of the bucket it resides in, and whether it can be downloaded or viewed.
3. If a file is not sealed, it cannot be `downloaded or viewed`.

#### Private File Access

Accessing private file via Universal Endpoints is available now.

1. Just browse an universal endpoint URL link, which points to a private file that you have access to read.
2. Click the "connect wallet" button in the page

    ![Connect wallet](../../../../static/asset/503-univ_connect_wallet.png#univ)

3. Sign via the wallet to provide your identity, so that later SPs can verify your access permission

    ![Sign](../../../../static/asset/505-univ_sign.png#univ)

4. If your account doesn't have the read access to the target object, you can contact the object owner to ask for access permission.

    ![Need Access](../../../../static/asset/504-univ_need_access.png#univ)
