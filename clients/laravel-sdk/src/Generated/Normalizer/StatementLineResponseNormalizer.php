<?php

namespace FlowCatalyst\Generated\Normalizer;

use Jane\Component\JsonSchemaRuntime\Reference;
use FlowCatalyst\Generated\Runtime\Normalizer\CheckArray;
use FlowCatalyst\Generated\Runtime\Normalizer\ValidatorTrait;
use Symfony\Component\Serializer\Normalizer\DenormalizerAwareInterface;
use Symfony\Component\Serializer\Normalizer\DenormalizerAwareTrait;
use Symfony\Component\Serializer\Normalizer\DenormalizerInterface;
use Symfony\Component\Serializer\Normalizer\NormalizerAwareInterface;
use Symfony\Component\Serializer\Normalizer\NormalizerAwareTrait;
use Symfony\Component\Serializer\Normalizer\NormalizerInterface;
class StatementLineResponseNormalizer implements DenormalizerInterface, NormalizerInterface, DenormalizerAwareInterface, NormalizerAwareInterface
{
    use DenormalizerAwareTrait;
    use NormalizerAwareTrait;
    use CheckArray;
    use ValidatorTrait;
    public function supportsDenormalization(mixed $data, string $type, ?string $format = null, array $context = []): bool
    {
        return $type === \FlowCatalyst\Generated\Model\StatementLineResponse::class;
    }
    public function supportsNormalization(mixed $data, ?string $format = null, array $context = []): bool
    {
        return is_object($data) && get_class($data) === \FlowCatalyst\Generated\Model\StatementLineResponse::class;
    }
    public function denormalize(mixed $data, string $type, ?string $format = null, array $context = []): mixed
    {
        $object = new \FlowCatalyst\Generated\Model\StatementLineResponse();
        if (null === $data || false === \is_array($data)) {
            return $object;
        }
        if (isset($data['$ref']) && !isset($data['type']) && !isset($data['properties']) && !isset($data['allOf'])) {
            return new Reference($data['$ref'], $context['document-origin']);
        }
        if (isset($data['$recursiveRef'])) {
            return new Reference($data['$recursiveRef'], $context['document-origin']);
        }
        if (\array_key_exists('adjustmentQuantity', $data) && $data['adjustmentQuantity'] !== null) {
            $object->setAdjustmentQuantity($data['adjustmentQuantity']);
        }
        elseif (\array_key_exists('adjustmentQuantity', $data) && $data['adjustmentQuantity'] === null) {
            $object->setAdjustmentQuantity(null);
        }
        if (\array_key_exists('adjustments', $data) && $data['adjustments'] !== null) {
            $object->setAdjustments($data['adjustments']);
        }
        elseif (\array_key_exists('adjustments', $data) && $data['adjustments'] === null) {
            $object->setAdjustments(null);
        }
        if (\array_key_exists('applicationCode', $data) && $data['applicationCode'] !== null) {
            $object->setApplicationCode($data['applicationCode']);
        }
        elseif (\array_key_exists('applicationCode', $data) && $data['applicationCode'] === null) {
            $object->setApplicationCode(null);
        }
        if (\array_key_exists('entries', $data) && $data['entries'] !== null) {
            $object->setEntries($data['entries']);
        }
        elseif (\array_key_exists('entries', $data) && $data['entries'] === null) {
            $object->setEntries(null);
        }
        if (\array_key_exists('lateEntries', $data) && $data['lateEntries'] !== null) {
            $object->setLateEntries($data['lateEntries']);
        }
        elseif (\array_key_exists('lateEntries', $data) && $data['lateEntries'] === null) {
            $object->setLateEntries(null);
        }
        if (\array_key_exists('lateQuantity', $data) && $data['lateQuantity'] !== null) {
            $object->setLateQuantity($data['lateQuantity']);
        }
        elseif (\array_key_exists('lateQuantity', $data) && $data['lateQuantity'] === null) {
            $object->setLateQuantity(null);
        }
        if (\array_key_exists('meter', $data) && $data['meter'] !== null) {
            $object->setMeter($data['meter']);
        }
        elseif (\array_key_exists('meter', $data) && $data['meter'] === null) {
            $object->setMeter(null);
        }
        if (\array_key_exists('meterName', $data) && $data['meterName'] !== null) {
            $object->setMeterName($data['meterName']);
        }
        elseif (\array_key_exists('meterName', $data) && $data['meterName'] === null) {
            $object->setMeterName(null);
        }
        if (\array_key_exists('quantity', $data) && $data['quantity'] !== null) {
            $object->setQuantity($data['quantity']);
        }
        elseif (\array_key_exists('quantity', $data) && $data['quantity'] === null) {
            $object->setQuantity(null);
        }
        if (\array_key_exists('subdomain', $data) && $data['subdomain'] !== null) {
            $object->setSubdomain($data['subdomain']);
        }
        elseif (\array_key_exists('subdomain', $data) && $data['subdomain'] === null) {
            $object->setSubdomain(null);
        }
        if (\array_key_exists('unit', $data) && $data['unit'] !== null) {
            $object->setUnit($data['unit']);
        }
        elseif (\array_key_exists('unit', $data) && $data['unit'] === null) {
            $object->setUnit(null);
        }
        return $object;
    }
    public function normalize(mixed $data, ?string $format = null, array $context = []): array|string|int|float|bool|\ArrayObject|null
    {
        $dataArray = [];
        $dataArray['adjustmentQuantity'] = $data->getAdjustmentQuantity();
        $dataArray['adjustments'] = $data->getAdjustments();
        $dataArray['applicationCode'] = $data->getApplicationCode();
        $dataArray['entries'] = $data->getEntries();
        $dataArray['lateEntries'] = $data->getLateEntries();
        $dataArray['lateQuantity'] = $data->getLateQuantity();
        $dataArray['meter'] = $data->getMeter();
        $dataArray['meterName'] = $data->getMeterName();
        $dataArray['quantity'] = $data->getQuantity();
        $dataArray['subdomain'] = $data->getSubdomain();
        $dataArray['unit'] = $data->getUnit();
        return $dataArray;
    }
    public function getSupportedTypes(?string $format = null): array
    {
        return [\FlowCatalyst\Generated\Model\StatementLineResponse::class => false];
    }
}