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
class UpdateFlagRequestNormalizer implements DenormalizerInterface, NormalizerInterface, DenormalizerAwareInterface, NormalizerAwareInterface
{
    use DenormalizerAwareTrait;
    use NormalizerAwareTrait;
    use CheckArray;
    use ValidatorTrait;
    public function supportsDenormalization(mixed $data, string $type, ?string $format = null, array $context = []): bool
    {
        return $type === \FlowCatalyst\Generated\Model\UpdateFlagRequest::class;
    }
    public function supportsNormalization(mixed $data, ?string $format = null, array $context = []): bool
    {
        return is_object($data) && get_class($data) === \FlowCatalyst\Generated\Model\UpdateFlagRequest::class;
    }
    public function denormalize(mixed $data, string $type, ?string $format = null, array $context = []): mixed
    {
        $object = new \FlowCatalyst\Generated\Model\UpdateFlagRequest();
        if (null === $data || false === \is_array($data)) {
            return $object;
        }
        if (isset($data['$ref']) && !isset($data['type']) && !isset($data['properties']) && !isset($data['allOf'])) {
            return new Reference($data['$ref'], $context['document-origin']);
        }
        if (isset($data['$recursiveRef'])) {
            return new Reference($data['$recursiveRef'], $context['document-origin']);
        }
        if (\array_key_exists('clearDefaultOverride', $data) && \is_int($data['clearDefaultOverride'])) {
            $data['clearDefaultOverride'] = (bool) $data['clearDefaultOverride'];
        }
        if (\array_key_exists('killed', $data) && \is_int($data['killed'])) {
            $data['killed'] = (bool) $data['killed'];
        }
        if (\array_key_exists('rotateSalt', $data) && \is_int($data['rotateSalt'])) {
            $data['rotateSalt'] = (bool) $data['rotateSalt'];
        }
        if (\array_key_exists('$schema', $data) && $data['$schema'] !== null) {
            $object->setDollarSchema($data['$schema']);
            unset($data['$schema']);
        }
        elseif (\array_key_exists('$schema', $data) && $data['$schema'] === null) {
            $object->setDollarSchema(null);
            unset($data['$schema']);
        }
        if (\array_key_exists('clearDefaultOverride', $data) && $data['clearDefaultOverride'] !== null) {
            $object->setClearDefaultOverride($data['clearDefaultOverride']);
            unset($data['clearDefaultOverride']);
        }
        elseif (\array_key_exists('clearDefaultOverride', $data) && $data['clearDefaultOverride'] === null) {
            $object->setClearDefaultOverride(null);
            unset($data['clearDefaultOverride']);
        }
        if (\array_key_exists('defaultOverride', $data) && $data['defaultOverride'] !== null) {
            $object->setDefaultOverride($data['defaultOverride']);
            unset($data['defaultOverride']);
        }
        elseif (\array_key_exists('defaultOverride', $data) && $data['defaultOverride'] === null) {
            $object->setDefaultOverride(null);
            unset($data['defaultOverride']);
        }
        if (\array_key_exists('killed', $data) && $data['killed'] !== null) {
            $object->setKilled($data['killed']);
            unset($data['killed']);
        }
        elseif (\array_key_exists('killed', $data) && $data['killed'] === null) {
            $object->setKilled(null);
            unset($data['killed']);
        }
        if (\array_key_exists('rotateSalt', $data) && $data['rotateSalt'] !== null) {
            $object->setRotateSalt($data['rotateSalt']);
            unset($data['rotateSalt']);
        }
        elseif (\array_key_exists('rotateSalt', $data) && $data['rotateSalt'] === null) {
            $object->setRotateSalt(null);
            unset($data['rotateSalt']);
        }
        if (\array_key_exists('rules', $data) && $data['rules'] !== null) {
            $values = [];
            foreach ($data['rules'] as $value) {
                $values[] = $this->denormalizer->denormalize($value, \FlowCatalyst\Generated\Model\RuleDTO::class, 'json', $context);
            }
            $object->setRules($values);
            unset($data['rules']);
        }
        elseif (\array_key_exists('rules', $data) && $data['rules'] === null) {
            $object->setRules(null);
            unset($data['rules']);
        }
        foreach ($data as $key => $value_1) {
            if (preg_match('/.*/', (string) $key)) {
                $object[$key] = $value_1;
            }
        }
        return $object;
    }
    public function normalize(mixed $data, ?string $format = null, array $context = []): array|string|int|float|bool|\ArrayObject|null
    {
        $dataArray = [];
        if ($data->isInitialized('clearDefaultOverride') && null !== $data->getClearDefaultOverride()) {
            $dataArray['clearDefaultOverride'] = $data->getClearDefaultOverride();
        }
        if ($data->isInitialized('defaultOverride') && null !== $data->getDefaultOverride()) {
            $dataArray['defaultOverride'] = $data->getDefaultOverride();
        }
        if ($data->isInitialized('killed') && null !== $data->getKilled()) {
            $dataArray['killed'] = $data->getKilled();
        }
        if ($data->isInitialized('rotateSalt') && null !== $data->getRotateSalt()) {
            $dataArray['rotateSalt'] = $data->getRotateSalt();
        }
        if ($data->isInitialized('rules') && null !== $data->getRules()) {
            $values = [];
            foreach ($data->getRules() as $value) {
                $values[] = $value === null ? null : new \FlowCatalyst\Generated\Runtime\JsonObject($this->normalizer->normalize($value, 'json', $context));
            }
            $dataArray['rules'] = $values;
        }
        foreach ($data->additionalPropertyEntries() as $key => $value_1) {
            if (preg_match('/.*/', (string) $key)) {
                $dataArray[$key] = $value_1;
            }
        }
        return $dataArray;
    }
    public function getSupportedTypes(?string $format = null): array
    {
        return [\FlowCatalyst\Generated\Model\UpdateFlagRequest::class => false];
    }
}