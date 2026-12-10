<?php

declare(strict_types=1);

namespace FlowCatalyst\Tests\Unit\Webhook;

use FlowCatalyst\Exceptions\DeliveryParseException;
use FlowCatalyst\Webhook\Delivery;
use Illuminate\Http\Request;
use PHPUnit\Framework\Attributes\DataProvider;
use PHPUnit\Framework\TestCase;

final class DeliveryTest extends TestCase
{
    private const FULL = <<<'JSON'
{
  "attemptNumber": 2,
  "clientCode": "acme",
  "clientId": "clt_0HZXEQ5Y8JY5Z",
  "data": {"orderId":"ord_1","total":129.95,"lines":[{"sku":"SKU-42","quantity":2}]},
  "dataContentType": "application/json",
  "id": "0J0QNBQ5D4XKA",
  "messageGroup": "sales:order:ord_1",
  "correlationId": "corr-1",
  "source": "orders:sales",
  "subject": "sales.order.ord_1",
  "time": "2026-03-14T09:30:00.123Z",
  "type": "orders:sales:order:placed",
  "someFutureMember": {"x": 1}
}
JSON;

    public function testFullBody(): void
    {
        $d = Delivery::fromJson(self::FULL);

        $this->assertSame('0J0QNBQ5D4XKA', $d->id);
        $this->assertSame('orders:sales:order:placed', $d->type);
        $this->assertSame(2, $d->attemptNumber);
        $this->assertSame('2026-03-14T09:30:00.123+00:00', $d->time?->format('Y-m-d\TH:i:s.vP'));
        $this->assertSame('application/json', $d->dataContentType);
        $this->assertSame('orders:sales', $d->source);
        $this->assertSame('sales.order.ord_1', $d->subject);
        $this->assertSame('corr-1', $d->correlationId);
        $this->assertSame('sales:order:ord_1', $d->messageGroup);
        $this->assertSame('clt_0HZXEQ5Y8JY5Z', $d->clientId);
        $this->assertSame('acme', $d->clientCode);
        $this->assertSame('ord_1', $d->data['orderId']);
        $this->assertSame(129.95, $d->data['total']);
        $this->assertSame(2, $d->data['lines'][0]['quantity']);
        $this->assertSame([], $d->contextData);
    }

    public function testContextData(): void
    {
        $body = '{"id":"j1","type":"t","attemptNumber":1,"data":{},"contextData":['
            . '{"key":"sourceEventId","value":"legacy-42"},{"key":"tenant","value":"acme"},'
            . '{"key":"sourceEventId","value":"legacy-43"},{"key":"empty","value":"","extra":1}]}';
        $d = Delivery::fromJson($body);

        $this->assertSame([
            ['key' => 'sourceEventId', 'value' => 'legacy-42'],
            ['key' => 'tenant', 'value' => 'acme'],
            ['key' => 'sourceEventId', 'value' => 'legacy-43'],
            ['key' => 'empty', 'value' => ''],
        ], $d->contextData);
        $this->assertSame('legacy-42', $d->contextValue('sourceEventId'));
        $this->assertSame('', $d->contextValue('empty'));
        $this->assertNull($d->contextValue('missing'));
    }

    public function testContextDataAbsentNullOrEmptyIsEmpty(): void
    {
        foreach (['', ',"contextData":null', ',"contextData":[]'] as $extra) {
            $d = Delivery::fromJson('{"id":"j1","type":"t","attemptNumber":1' . $extra . '}');
            $this->assertSame([], $d->contextData);
            $this->assertNull($d->contextValue('sourceEventId'));
        }
        // Constructed without it (positional arguments of before): empty.
        $this->assertSame([], (new Delivery('j1', 't', 1))->contextData);
    }

    public function testMinimalBody(): void
    {
        $d = Delivery::fromJson('{"id":"j1","type":"a:b:c:d","attemptNumber":1}');

        $this->assertSame('j1', $d->id);
        $this->assertNull($d->time);
        $this->assertNull($d->clientId);
        $this->assertNull($d->data);
    }

    public function testNullsAreAbsent(): void
    {
        $d = Delivery::fromJson('{"id":"j1","type":"t","attemptNumber":3,"time":null,"dataContentType":null,'
            . '"source":null,"subject":null,"correlationId":null,"messageGroup":null,"clientId":null,'
            . '"clientCode":null,"data":null}');

        $this->assertSame(3, $d->attemptNumber);
        $this->assertNull($d->time);
        $this->assertNull($d->source);
        $this->assertNull($d->clientCode);
        $this->assertNull($d->data);
    }

    public function testNonJsonPayloadArrivesAsString(): void
    {
        $d = Delivery::fromJson('{"id":"j","type":"t","attemptNumber":1,"data":"plain text"}');

        $this->assertSame('plain text', $d->data);
    }

    public function testFromRequestReadsRawContent(): void
    {
        $request = Request::create('/hook', 'POST', [], [], [], ['CONTENT_TYPE' => 'application/json'], self::FULL);

        $this->assertSame('0J0QNBQ5D4XKA', Delivery::fromRequest($request)->id);
    }

    public function testTimeWithoutFractionIsAccepted(): void
    {
        $d = Delivery::fromJson('{"id":"j","type":"t","attemptNumber":1,"time":"2026-03-14T11:30:00+02:00"}');

        $this->assertSame('2026-03-14T09:30:00+00:00', $d->time?->format('c'));
    }

    /** @return array<string, array{string, string, ?string}> */
    public static function badBodies(): array
    {
        return [
            'invalid json' => ['{"id":', DeliveryParseException::INVALID_JSON, null],
            'empty body' => ['', DeliveryParseException::INVALID_JSON, null],
            'array' => ['[1]', DeliveryParseException::NOT_OBJECT, null],
            'empty array' => ['[]', DeliveryParseException::NOT_OBJECT, null],
            'scalar' => ['"x"', DeliveryParseException::NOT_OBJECT, null],
            'missing id' => ['{"type":"t","attemptNumber":1}', DeliveryParseException::MISSING_FIELD, 'id'],
            'null id' => ['{"id":null,"type":"t","attemptNumber":1}', DeliveryParseException::MISSING_FIELD, 'id'],
            'empty id' => ['{"id":"","type":"t","attemptNumber":1}', DeliveryParseException::MISSING_FIELD, 'id'],
            'numeric id' => ['{"id":5,"type":"t","attemptNumber":1}', DeliveryParseException::INVALID_FIELD, 'id'],
            'missing type' => ['{"id":"i","attemptNumber":1}', DeliveryParseException::MISSING_FIELD, 'type'],
            'missing attempt' => ['{"id":"i","type":"t"}', DeliveryParseException::MISSING_FIELD, 'attemptNumber'],
            'attempt zero' => ['{"id":"i","type":"t","attemptNumber":0}', DeliveryParseException::INVALID_FIELD, 'attemptNumber'],
            'attempt negative' => ['{"id":"i","type":"t","attemptNumber":-2}', DeliveryParseException::INVALID_FIELD, 'attemptNumber'],
            'attempt fractional' => ['{"id":"i","type":"t","attemptNumber":1.5}', DeliveryParseException::INVALID_FIELD, 'attemptNumber'],
            'attempt string' => ['{"id":"i","type":"t","attemptNumber":"1"}', DeliveryParseException::INVALID_FIELD, 'attemptNumber'],
            'bad time' => ['{"id":"i","type":"t","attemptNumber":1,"time":"yesterday"}', DeliveryParseException::INVALID_FIELD, 'time'],
            'non-string source' => ['{"id":"i","type":"t","attemptNumber":1,"source":7}', DeliveryParseException::INVALID_FIELD, 'source'],
            'contextData object' => ['{"id":"i","type":"t","attemptNumber":1,"contextData":{"key":"a","value":"b"}}', DeliveryParseException::INVALID_FIELD, 'contextData'],
            'contextData string' => ['{"id":"i","type":"t","attemptNumber":1,"contextData":"x"}', DeliveryParseException::INVALID_FIELD, 'contextData'],
            'contextData string element' => ['{"id":"i","type":"t","attemptNumber":1,"contextData":["a"]}', DeliveryParseException::INVALID_FIELD, 'contextData'],
            'contextData null element' => ['{"id":"i","type":"t","attemptNumber":1,"contextData":[null]}', DeliveryParseException::INVALID_FIELD, 'contextData'],
            'contextData missing value' => ['{"id":"i","type":"t","attemptNumber":1,"contextData":[{"key":"a"}]}', DeliveryParseException::INVALID_FIELD, 'contextData'],
            'contextData numeric value' => ['{"id":"i","type":"t","attemptNumber":1,"contextData":[{"key":"a","value":1}]}', DeliveryParseException::INVALID_FIELD, 'contextData'],
            'contextData null key' => ['{"id":"i","type":"t","attemptNumber":1,"contextData":[{"key":null,"value":"b"}]}', DeliveryParseException::INVALID_FIELD, 'contextData'],
        ];
    }

    #[DataProvider('badBodies')]
    public function testMalformedBodiesThrow(string $body, string $reason, ?string $field): void
    {
        try {
            Delivery::fromJson($body);
            $this->fail('expected DeliveryParseException');
        } catch (DeliveryParseException $e) {
            $this->assertSame($reason, $e->reason());
            $this->assertSame($field, $e->field());
            $this->assertSame(400, $e->getCode());
        }
    }
}
